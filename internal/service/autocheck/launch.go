package autocheck

import (
	"bytes"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/levelConfig"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
)

// All launch paths, including scheduled jobs and automatic retries, come here
// with ArchiveMu held. Prepare the scripts before taking down a running world.
func (s *Service) launchLocked(cluster, world string, restart bool) error {
	levels := levelConfig.NewLevelConfigUtils(s.paths)
	cfg, err := levels.GetLevelConfig(cluster)
	if err != nil {
		return err
	}
	script, err := os.ReadFile("static/customcommands.lua")
	if err != nil {
		return fmt.Errorf("读取玩家指令脚本失败: %w", err)
	}
	if len(bytes.TrimSpace(script)) == 0 {
		return errors.New("玩家指令脚本为空")
	}
	var batch fileUtils.Batch
	defer batch.Cleanup()
	found := false
	for _, item := range cfg.LevelList {
		if world != "" && item.File != world {
			continue
		}
		found = true
		path := filepath.Join(s.paths.LevelPath(cluster, item.File), "customcommands.lua")
		if err := batch.Stage(path, script); err != nil {
			return fmt.Errorf("准备 %s 玩家指令失败: %w", item.File, err)
		}
	}
	if !found {
		return fmt.Errorf("世界不存在: %s", world)
	}
	if err := batch.Commit(); err != nil {
		return fmt.Errorf("写入玩家指令脚本失败: %w", err)
	}

	if world == "" {
		err = s.Process.StartAll(cluster)
	} else {
		// Windows Start is a no-op for a running world. Stop waits for exit.
		if runtime.GOOS == "windows" {
			up, statusErr := s.Process.Status(cluster, world)
			if statusErr != nil || up && !restart {
				return statusErr
			}
			if up {
				if err := s.Process.Stop(cluster, world); err != nil {
					return err
				}
			}
		}
		err = s.Process.Start(cluster, world)
	}
	var partial *game.StartAllError
	if err != nil && !errors.As(err, &partial) {
		return err
	}
	// Metadata failure must not cause a second launch of a successful world.
	if version, readErr := s.paths.GetLocalDstVersion(cluster); readErr == nil && version > 0 {
		for i := range cfg.LevelList {
			item := &cfg.LevelList[i]
			if world != "" && item.File != world || partial != nil && !slices.Contains(partial.Started, item.File) {
				continue
			}
			item.RunVersion, item.Version = version, version
		}
		if saveErr := levels.SaveLevelConfig(cluster, cfg); saveErr != nil {
			log.Println("记录世界运行版本失败", cluster, saveErr)
		}
	}
	return err
}
