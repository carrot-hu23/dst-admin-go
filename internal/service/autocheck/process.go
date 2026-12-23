package autocheck

import (
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// ArchiveMu serializes lifecycle changes, stop flags, restart tasks and archive
// replacement. Methods suffixed Locked are called with that lock already held.
func (s *Service) resetStopsIfReplaced() {
	if generation := s.paths.ArchiveGeneration(); s.stoppedGeneration != generation {
		s.stoppedGeneration = generation
		s.stopped = make(map[string]map[string]bool)
	}
}

// An explicit stop stays in force until the next explicit start.
func (s *Service) mark(cluster, level string, stopped bool) error {
	s.resetStopsIfReplaced()
	if level == "" || s.stopped[cluster] == nil {
		s.stopped[cluster] = make(map[string]bool)
	}
	s.stopped[cluster][level] = stopped
	if err := s.cancelRestartsLocked(cluster, level); err != nil {
		// Keep the stop flag in memory, but never report durable cancellation
		// when a panel restart could still replay an older journal.
		return fmt.Errorf("操作已执行，但清理待重启任务失败，请检查存档目录: %w", err)
	}
	return nil
}

func (s *Service) isStopped(cluster, level string) bool {
	s.resetStopsIfReplaced()
	stopped, ok := s.stopped[cluster][level]
	if !ok {
		return s.stopped[cluster][""]
	}
	return stopped
}

func (s *Service) Stop(cluster, level string) error {
	if err := s.paths.LockEdit(); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	return s.StopLocked(cluster, level)
}

func (s *Service) StopLocked(cluster, level string) error {
	if err := s.Process.Stop(cluster, level); err != nil {
		return err
	}
	return s.mark(cluster, level, true)
}

func (s *Service) StopAll(cluster string) error {
	if err := s.paths.LockEdit(); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	if err := s.Process.StopAll(cluster); err != nil {
		// A partial stop must not revive the worlds which did exit.
		levels, readErr := s.levels(cluster)
		if readErr == nil {
			for _, item := range levels {
				if up, statusErr := s.Process.Status(cluster, item.File); statusErr == nil && !up {
					err = errors.Join(err, s.mark(cluster, item.File, true))
				}
			}
		}
		return err
	}
	return s.mark(cluster, "", true)
}

func (s *Service) Start(cluster, level string) error {
	if err := s.paths.LockEdit(); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	if level == "" {
		return errors.New("未指定启动世界")
	}
	if err := s.launchLocked(cluster, level, false); err != nil {
		return err
	}
	return s.mark(cluster, level, false)
}

func (s *Service) StartAll(cluster string) error {
	if err := s.paths.LockEdit(); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	if err := s.launchLocked(cluster, "", false); err != nil {
		var partial *game.StartAllError
		if errors.As(err, &partial) {
			for _, level := range partial.Started {
				err = errors.Join(err, s.mark(cluster, level, false))
			}
		}
		return err
	}
	return s.mark(cluster, "", false)
}

var shutdownCommand = regexp.MustCompile(`^\s*(c_shutdown|TheSim:Quit)\s*\(`)

func (s *Service) Command(cluster, level, command string) error {
	if !shutdownCommand.MatchString(command) {
		return s.Process.Command(cluster, level, command)
	}
	if err := s.paths.LockEdit(); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	if err := s.Process.Command(cluster, level, command); err != nil {
		return err
	}
	return s.mark(cluster, level, true)
}

func (s *Service) recoverWorld(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, state *observation) error {
	if err := s.paths.LockGeneration(state.generation); err != nil {
		return err
	}
	defer s.paths.ArchiveMu.Unlock()
	if s.isStopped(row.ClusterName, row.Uuid) {
		*state = observation{generation: state.generation}
		return nil
	}
	up, err := s.Process.Status(row.ClusterName, row.Uuid)
	if err != nil {
		return err
	}
	if up {
		*state = observation{generation: state.generation, armed: true}
		return nil
	}
	// Never infer a crash from a stopped world at panel startup or rule enable.
	if !state.armed {
		return nil
	}
	// screen returning successfully only acknowledges the launch. Keep the
	// rule armed until a later poll actually observes the world running.
	if state.verifyRecovery {
		state.verifyRecovery = false
		return errors.New("宕机恢复后未检测到运行中的世界，将重试")
	}
	if state.pending == "" && state.recoveryAttempts == 0 {
		state.pending = levelDown
		return nil
	}
	if time.Now().Before(state.retryAfter) || !s.current(ctx, row, cfg, state.generation) {
		return nil
	}
	state.recoveryAttempts++
	state.retryAfter = time.Now().Add(retryDelay(state.recoveryAttempts))
	if err := s.launchLocked(row.ClusterName, row.Uuid, false); err != nil {
		return err
	}
	state.verifyRecovery = true
	return nil
}
