package autocheck

import (
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Only unfinished restarts are durable. Crash detection still has to observe
// a running world in the current archive before it can start anything.
type restartTarget struct {
	Level             string
	Attempted, Verify bool
	Failures          int
	Next              time.Time
}

type restartJournal map[uint][]restartTarget

// All journal reads and writes are protected by ArchiveMu. A rule edit keeps
// the same ID. Restoring a backup discards its private journal before publishing.
func (s *Service) journalLocked(cluster string) (restartJournal, error) {
	jobs := make(restartJournal)
	data, err := os.ReadFile(filepath.Join(s.paths.ClusterPath(cluster), archive.RestartJournal))
	if os.IsNotExist(err) {
		return jobs, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &jobs); err != nil || jobs == nil {
		return nil, errors.New("待重启任务记录无效")
	}
	return jobs, nil
}

func (s *Service) saveJournalLocked(cluster string, jobs restartJournal) error {
	path := filepath.Join(s.paths.ClusterPath(cluster), archive.RestartJournal)
	if len(jobs) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(jobs)
	if err != nil {
		return err
	}
	return fileUtils.WriteAtomic(path, data)
}

func (s *Service) clearRuleLocked(cluster string, id uint) error {
	jobs, err := s.journalLocked(cluster)
	if err != nil {
		return err
	}
	if _, ok := jobs[id]; !ok {
		return nil
	}
	delete(jobs, id)
	return s.saveJournalLocked(cluster, jobs)
}

func (s *Service) cancelRestartsLocked(cluster, level string) error {
	jobs, err := s.journalLocked(cluster)
	if err != nil {
		return err
	}
	changed := false
	for id, targets := range jobs {
		left := slices.DeleteFunc(targets, func(t restartTarget) bool { return level == "" || t.Level == level })
		if len(left) != len(targets) {
			changed = true
			jobs[id] = left
			if len(left) == 0 {
				delete(jobs, id)
			}
		}
	}
	if !changed {
		return nil
	}
	return s.saveJournalLocked(cluster, jobs)
}

func (s *Service) queueRestarts(row model.AutoCheck, worlds []string, generation uint64) error {
	if len(worlds) == 0 {
		return nil
	}
	if err := s.paths.LockGeneration(generation); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	// Editing the interval or announcement during installation must not lose
	// the result. An explicitly disabled rule, however, must not be rearmed.
	var active model.AutoCheck
	if err := s.db.First(&active, row.ID).Error; err != nil {
		return err
	}
	if active.Enable != 1 || active.ClusterName != row.ClusterName || active.Uuid != row.Uuid || active.CheckType != row.CheckType {
		return nil
	}
	jobs, err := s.journalLocked(row.ClusterName)
	if err != nil {
		return err
	}
	targets := jobs[row.ID]
	for _, world := range worlds {
		if s.isStopped(row.ClusterName, world) {
			continue
		}
		target := restartTarget{Level: world}
		i := slices.IndexFunc(targets, func(t restartTarget) bool { return t.Level == world })
		if i >= 0 {
			targets[i] = target
		} else {
			targets = append(targets, target)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	jobs[row.ID] = targets
	return s.saveJournalLocked(row.ClusterName, jobs)
}

func (s *Service) restartTargets(row model.AutoCheck, generation uint64) ([]restartTarget, error) {
	if err := s.paths.LockGeneration(generation); err != nil {
		return nil, err
	}
	defer s.paths.ArchiveMu.Unlock()
	jobs, err := s.journalLocked(row.ClusterName)
	return jobs[row.ID], err
}

func (s *Service) retryRestarts(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, generation uint64) (bool, error) {
	targets, err := s.restartTargets(row, generation)
	if err != nil || len(targets) == 0 {
		return false, err
	}
	s.updates.Lock()
	defer s.updates.Unlock()
	pending := false
	var failures error
	for _, target := range targets {
		if ctx.Err() != nil || generation != s.paths.ArchiveGeneration() {
			return true, failures
		}
		if time.Now().Before(target.Next) {
			pending = true
			continue
		}
		keep, err := s.retryRestart(ctx, row, cfg, generation, target.Level)
		pending = pending || keep
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("%s: %w", target.Level, err))
		}
	}
	return pending, failures
}

// Hold ArchiveMu for one world only. A manual stop or rule edit between two
// launches can cancel the next target, so always reread its current record.
func (s *Service) retryRestart(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, generation uint64, world string) (bool, error) {
	if err := s.paths.LockGeneration(generation); err != nil {
		return false, err
	}
	defer s.paths.ArchiveMu.Unlock()
	cluster := row.ClusterName
	jobs, err := s.journalLocked(cluster)
	if err != nil {
		return false, err
	}
	targets := jobs[row.ID]
	i := slices.IndexFunc(targets, func(t restartTarget) bool { return t.Level == world })
	if i < 0 {
		return false, nil
	}
	target := &targets[i]
	if time.Now().Before(target.Next) || !s.current(ctx, row, cfg, generation) {
		return true, nil
	}
	levels, err := s.levels(cluster)
	if err != nil {
		return true, err
	}
	available := false
	for _, item := range levels {
		if item.File == world && (row.CheckType == gameUpdate || row.Uuid == world) {
			available = true
			break
		}
	}
	var attemptErr error
	if available && !s.isStopped(cluster, world) {
		up, statusErr := s.Process.Status(cluster, world)
		switch {
		case statusErr != nil:
			attemptErr = statusErr
		case target.Verify:
			target.Verify = false
			if !up {
				attemptErr = errors.New("启动后未检测到运行中的世界，将重试")
			}
		case up || target.Attempted:
			// Persist intent before a launch can stop a running world.
			target.Attempted = true
			if err := s.saveJournalLocked(cluster, jobs); err != nil {
				return true, err
			}
			log.Println("自动更新重启世界", cluster, world)
			attemptErr = s.launchLocked(cluster, world, true)
			target.Verify = attemptErr == nil
		}
	} else {
		target.Verify = false
	}
	if attemptErr != nil {
		target.Failures++
		target.Next = time.Now().Add(retryDelay(target.Failures))
	}
	keep := attemptErr != nil || target.Verify
	if !keep {
		jobs[row.ID] = slices.Delete(targets, i, i+1)
		if len(jobs[row.ID]) == 0 {
			delete(jobs, row.ID)
		}
	}
	return keep, errors.Join(attemptErr, s.saveJournalLocked(cluster, jobs))
}
