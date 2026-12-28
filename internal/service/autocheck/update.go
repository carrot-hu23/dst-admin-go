package autocheck

import (
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/update"
	"errors"
	"log"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Capture only running worlds, then intersect with live state again immediately
// before restarting each one. Never use StartAll for an automatic update.
func (s *Service) targets(row model.AutoCheck, generation uint64) ([]string, error) {
	if err := s.paths.LockGeneration(generation); err != nil {
		return nil, err
	}
	defer s.paths.ArchiveMu.Unlock()
	levels, err := s.levels(row.ClusterName)
	if err != nil {
		return nil, err
	}
	var targets []string
	var worlds map[string]game.DstPsAux
	if runtime.GOOS == "linux" {
		worlds, err = game.LinuxWorldProcesses(row.ClusterName)
		if err != nil {
			return nil, err
		}
	}
	for _, level := range levels {
		if row.CheckType == levelMod && row.Uuid != level.File || s.isStopped(row.ClusterName, level.File) {
			continue
		}
		_, up := worlds[level.File]
		if worlds == nil {
			up, err = s.Process.Status(row.ClusterName, level.File)
			if err != nil {
				return nil, err
			}
		}
		if up {
			targets = append(targets, level.File)
		}
	}
	return targets, nil
}

func (s *Service) revision(ctx context.Context, row model.AutoCheck, modWanted string) (string, error) {
	if row.CheckType == levelMod {
		return s.modRevision(ctx, row.ClusterName, row.Uuid, modWanted)
	}
	local, err := s.paths.GetLocalDstVersion(row.ClusterName)
	if err != nil || local <= 0 {
		return "", err
	}
	latest, err := s.paths.GetLastDstVersionContext(ctx)
	if err != nil || latest <= local {
		return "", err
	}
	return strconv.FormatInt(latest, 10), nil
}

func (s *Service) checkUpdate(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, state *observation) error {
	// A mod install is performed by restarting its one world. A game install
	// has its own disk revision and must not wait for a failed shard to boot.
	if row.CheckType == levelMod {
		if pending, err := s.retryRestarts(ctx, row, cfg, state.generation); pending || err != nil {
			return err
		}
		return s.checkRevision(ctx, row, cfg, state)
	}
	err := s.checkRevision(ctx, row, cfg, state)
	if ctx.Err() != nil {
		return err
	}
	_, restartErr := s.retryRestarts(ctx, row, cfg, state.generation)
	if restartErr != nil {
		// A retry error must not reset the two-observation version check.
		log.Println("自动更新重启世界失败", row.ClusterName, restartErr)
	}
	return err
}

func (s *Service) checkRevision(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, state *observation) error {
	if row.CheckType == gameUpdate && (strings.TrimSpace(cfg.Steamcmd) == "" || strings.TrimSpace(cfg.InstallDir()) == "") {
		return errors.New("未配置 SteamCMD 或游戏安装目录")
	}
	if state.modWanted != "" {
		ready, err := s.modsInstalled(row.ClusterName, row.Uuid, state.modWanted)
		if err != nil {
			return err
		}
		if ready {
			state.modWanted = ""
			state.modAttempts = 0
			state.pending = ""
		} else if time.Now().Before(state.retryAfter) {
			return nil
		}
	}
	targets, err := s.targets(row, state.generation)
	if err != nil {
		return err
	}
	if row.CheckType == levelMod && len(targets) == 0 {
		state.pending = ""
		return nil
	}
	revision, err := s.revision(ctx, row, state.modWanted)
	if err != nil {
		if row.CheckType == gameUpdate {
			state.pending = ""
		}
		return err
	}
	if revision == "" {
		state.pending = ""
		return nil
	}
	if state.pending != revision {
		state.pending = revision
		return nil
	}
	state.pending = ""
	s.updates.Lock()
	defer s.updates.Unlock()
	if !s.current(ctx, row, cfg, state.generation) {
		return nil
	}
	if err := s.announce(ctx, row, targets, state.generation); err != nil {
		return err
	}
	if !s.current(ctx, row, cfg, state.generation) {
		return nil
	}
	// A manual update or a different shard using shared UGC may have caught up.
	now, err := s.revision(ctx, row, state.modWanted)
	if err != nil || now != revision || !s.current(ctx, row, cfg, state.generation) {
		return err
	}
	if row.CheckType == gameUpdate {
		installErr := s.updater.Update(row.ClusterName)
		if installErr != nil && !errors.Is(installErr, update.ErrPostUpdateRepair) {
			return installErr
		}
		wanted, _ := strconv.ParseInt(revision, 10, 64)
		version, err := s.paths.GetLocalDstVersion(row.ClusterName)
		if err != nil {
			return errors.Join(installErr, err)
		}
		if version < wanted {
			return errors.Join(installErr, errors.New("游戏版本未更新，跳过重启"))
		}
		// Linux Start retries repair before stopping a running process.
		// Register the installed revision even if this first repair failed.
		return errors.Join(installErr, s.queueRestarts(row, targets, state.generation))
	}
	if state.modWanted != revision {
		state.modAttempts = 0
	}
	state.modWanted = revision
	state.modAttempts++
	state.retryAfter = time.Now().Add(retryDelay(state.modAttempts))
	if err := s.queueRestarts(row, targets, state.generation); err != nil {
		return err
	}
	// The update mutex is already held. Only this shard needs a mod restart.
	_, err = s.retryRestart(ctx, row, cfg, state.generation, row.Uuid)
	return err
}

func retryDelay(failures int) time.Duration {
	return time.Duration(min(60, 5<<min(failures-1, 4))) * time.Minute
}

// Windows strips backslashes from console input. Encode as bytes so quotes,
// control characters and Lua syntax in an announcement always remain text.
func announcementCommand(line string) string {
	var parts []string
	for len(line) > 0 {
		n := min(100, len(line))
		bytes := make([]string, n)
		for i := 0; i < n; i++ {
			bytes[i] = strconv.Itoa(int(line[i]))
		}
		parts = append(parts, "string.char("+strings.Join(bytes, ",")+")")
		line = line[n:]
	}
	return "c_announce(" + strings.Join(parts, "..") + ")"
}

func (s *Service) announce(ctx context.Context, row model.AutoCheck, targets []string, generation uint64) error {
	if len(targets) == 0 || strings.TrimSpace(row.Announcement) == "" {
		return nil
	}
	for i := 0; i < row.Times; i++ {
		for _, line := range strings.Split(row.Announcement, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			command := announcementCommand(line)
			for _, level := range targets {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if generation != s.paths.ArchiveGeneration() {
					return errors.New("存档已变更，停止本次公告")
				}
				up, err := s.Process.Status(row.ClusterName, level)
				if err != nil {
					return err
				}
				if up {
					if err := s.Process.Command(row.ClusterName, level, command); err != nil {
						return err
					}
				}
			}
			if !wait(ctx, 300*time.Millisecond) {
				return ctx.Err()
			}
		}
		if !wait(ctx, time.Duration(row.Sleep)*time.Second) {
			return ctx.Err()
		}
	}
	return nil
}
