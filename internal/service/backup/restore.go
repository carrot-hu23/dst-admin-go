package backup

import (
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/levelConfig"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"dst-admin-go/internal/pkg/utils/dstUtils"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/pkg/utils/zip"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"

	"github.com/go-ini/ini"
)

// Never archive the output directory or discard it together with the old cluster.
func checkDirectories(cluster, backup string) error {
	info, err := os.Lstat(cluster)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: 存档目录无效", ErrConflict)
	}
	src, err := filepath.EvalSymlinks(cluster)
	if err != nil {
		return err
	}
	src, err = filepath.Abs(src)
	if err != nil {
		return err
	}
	dst, err := filepath.Abs(backup)
	if err != nil {
		return err
	}
	// Resolve the nearest existing parent even for a new backup directory.
	for {
		real, err := filepath.EvalSymlinks(dst)
		if err == nil {
			rel, err := filepath.Rel(src, real)
			if err == nil && filepath.IsLocal(rel) {
				return fmt.Errorf("%w: 备份目录不能位于存档内", ErrConflict)
			}
			return nil
		}
		if !os.IsNotExist(err) || filepath.Dir(dst) == dst {
			return err
		}
		dst = filepath.Dir(dst)
	}
}

func (b *BackupService) requireOffline(cluster, dir string) error {
	if _, ok := b.gameProcess.(*game.LinuxProcess); ok {
		worlds, err := game.LinuxWorldProcesses(cluster)
		if err != nil {
			return fmt.Errorf("查询世界状态失败: %w", err)
		}
		if len(worlds) > 0 {
			return fmt.Errorf("%w: 请先关闭该集群的所有世界", ErrConflict)
		}
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	levels := map[string]bool{"Master": true, "Caves": true}
	for _, entry := range entries {
		if entry.IsDir() {
			levels[entry.Name()] = true
		}
	}
	for level := range levels {
		running, err := b.gameProcess.Status(cluster, level)
		if err != nil {
			return fmt.Errorf("查询世界状态失败: %w", err)
		}
		if running {
			return fmt.Errorf("%w: 请先关闭世界 %s", ErrConflict, level)
		}
	}
	return nil
}

func validateCluster(dir string) ([]levelConfig.Item, error) {
	file := filepath.Join(dir, "cluster.ini")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, fmt.Errorf("%w: 缺少有效的 cluster.ini", ErrInvalid)
	}
	cfg, err := ini.Load(file)
	if err != nil || len(cfg.SectionStrings()) < 2 && len(cfg.Section("").Keys()) == 0 {
		return nil, fmt.Errorf("%w: cluster.ini 内容无效", ErrInvalid)
	}
	var manifest levelConfig.LevelConfig
	data, err := os.ReadFile(filepath.Join(dir, "level.json"))
	if os.IsNotExist(err) {
		// Vanilla saves and bundled templates have no panel manifest.
		manifest.LevelList = []levelConfig.Item{{File: "Master"}}
		if _, err := os.Lstat(filepath.Join(dir, "Caves")); err == nil {
			manifest.LevelList = append(manifest.LevelList, levelConfig.Item{File: "Caves"})
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else if err = json.Unmarshal(data, &manifest); err != nil || len(manifest.LevelList) == 0 {
		return nil, fmt.Errorf("%w: level.json 无效或世界列表为空", ErrInvalid)
	}
	seen := map[string]bool{}
	for _, item := range manifest.LevelList {
		name := item.File
		if !validName(name) || strings.Contains(name, "..") || seen[name] {
			return nil, fmt.Errorf("%w: 世界目录无效或重复 %q", ErrInvalid, name)
		}
		seen[name] = true
		world := filepath.Join(dir, name)
		if info, err := os.Lstat(world); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("%w: 缺少世界目录 %s", ErrInvalid, name)
		}
		path := filepath.Join(world, "server.ini")
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("%w: 缺少有效的 %s/server.ini", ErrInvalid, name)
		}
		if _, err := levelConfig.ReadServerIni(path, name == "Master"); err != nil {
			return nil, fmt.Errorf("%w: 无法解析 %s/server.ini: %v", ErrInvalid, name, err)
		}
	}
	if !seen["Master"] {
		return nil, fmt.Errorf("%w: 世界清单缺少 Master", ErrInvalid)
	}
	return manifest.LevelList, nil
}

func (b *BackupService) RestoreBackup(cluster, name string) error {
	return b.WithArchiveLock(func() error {
		cfg, err := b.config(cluster)
		if err != nil {
			return err
		}
		src, err := backupFile(cfg.Backup, name)
		if err != nil {
			return err
		}
		return b.replaceLocked(cfg, false, func(stage string) error {
			if err := zip.Unzip3(src, stage); err != nil {
				return fmt.Errorf("解压备份失败: %w", err)
			}
			return nil
		})
	})
}

// ApplyTemplate takes an offline backup and passes an empty directory to prepare.
func (b *BackupService) ApplyTemplate(clusterName string, prepare func(stage string) error) error {
	return b.WithArchiveLock(func() error {
		cfg, err := b.config(clusterName)
		if err != nil {
			return err
		}
		return b.replaceLocked(cfg, true, prepare)
	})
}

func (b *BackupService) replaceLocked(cfg dstConfig.DstConfig, template bool, prepare func(string) error) error {
	finish := b.archive.BeginReplacement()
	changed := false
	defer func() { finish(changed) }()
	if prepare == nil {
		return ErrInvalid
	}
	current, err := b.clusterPath(cfg.Cluster)
	if err != nil {
		return err
	}
	if err := b.requireOffline(cfg.Cluster, current); err != nil {
		return err
	}
	info, err := os.Lstat(current)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if exists && !template {
		if err := checkDirectories(current, cfg.Backup); err != nil {
			return err
		}
	}
	parent := filepath.Dir(current)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(parent, ".restore-*")
	if err != nil {
		return err
	}
	stage, old := filepath.Join(work, "stage"), filepath.Join(work, "original")
	// Never recursively remove work: it can hold the only copy after a failed rollback.
	defer os.Remove(work)
	if template {
		name := "(template)" + b.GenGameBackUpName(cfg.Cluster)
		if err := b.createLocked(cfg, current, name, false); err != nil {
			return fmt.Errorf("模板应用前备份失败: %w", err)
		}
		// Exercise the actual restore reader and manifest checks before replacing
		// the only live copy. Never restore the verification copy into current.
		check := filepath.Join(work, "check")
		defer os.RemoveAll(check)
		if err := zip.Unzip3(filepath.Join(cfg.Backup, name), check); err != nil {
			return fmt.Errorf("模板应用前备份无法解压，原存档未替换: %w", err)
		}
		if _, err := validateCluster(check); err != nil {
			return fmt.Errorf("模板应用前备份无法恢复，原存档未替换: %w", err)
		}
		if err := os.RemoveAll(check); err != nil {
			return fmt.Errorf("清理备份校验目录失败: %w", err)
		}
	}
	defer os.RemoveAll(stage)
	if err := os.Mkdir(stage, 0755); err != nil {
		return err
	}
	if err := prepare(stage); err != nil {
		return err
	}
	// An old backup may have been taken while an automatic restart was pending.
	if err := os.Remove(filepath.Join(stage, archive.RestartJournal)); err != nil && !os.IsNotExist(err) {
		return err
	}
	worlds, err := validateCluster(stage)
	if err != nil {
		return err
	}
	if exists {
		if err := os.Chmod(stage, info.Mode().Perm()); err != nil {
			return err
		}
	}
	active, err := b.config(cfg.Cluster)
	if err != nil {
		return err
	}
	if active != cfg {
		return fmt.Errorf("%w: 准备期间集群配置已变更", ErrConflict)
	}
	// Stage one deduplicated download list for every world in the validated
	// manifest. Do not publish subscriptions if the archive switch fails.
	var mods strings.Builder
	for _, world := range worlds {
		data, err := os.ReadFile(filepath.Join(stage, world.File, "modoverrides.lua"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		mods.Write(data)
		mods.WriteByte('\n')
	}
	var setup fileUtils.Batch
	defer setup.Cleanup()
	if len(dstUtils.WorkshopIds(mods.String())) > 0 {
		if err := dstUtils.StageModsSetup(&setup, cfg, mods.String()); err != nil {
			return fmt.Errorf("准备模组失败: %w", err)
		}
	}
	if err := b.requireOffline(cfg.Cluster, current); err != nil {
		return err
	}
	latest, err := os.Lstat(current)
	if exists && (err != nil || !os.SameFile(info, latest)) || !exists && !os.IsNotExist(err) {
		changed = true
		return fmt.Errorf("%w: 原存档目录已变更", ErrConflict)
	}
	if exists {
		if err := os.Rename(current, old); err != nil {
			return fmt.Errorf("保留原存档失败: %w", err)
		}
		changed = true
	}
	if err := os.Rename(stage, current); err != nil {
		if exists {
			if rollback := os.Rename(old, current); rollback != nil {
				return fmt.Errorf("切换和回滚均失败，原存档保留于 %s: %w", old, errors.Join(err, rollback))
			}
		}
		changed = false
		return fmt.Errorf("切换存档失败: %w", err)
	}
	changed = true
	if err := setup.Commit(); err != nil {
		if rollback := os.Rename(current, stage); rollback != nil {
			return fmt.Errorf("模组配置失败，撤回新存档失败，请检查 %s: %w", work, errors.Join(err, rollback))
		}
		if exists {
			if rollback := os.Rename(old, current); rollback != nil {
				return fmt.Errorf("模组配置及回滚失败，原存档保留于 %s: %w", old, errors.Join(err, rollback))
			}
		}
		changed = false
		return fmt.Errorf("模组配置失败，已撤回新存档: %w", err)
	}
	if exists {
		if err := os.RemoveAll(old); err != nil {
			log.Printf("已切换存档，清理旧目录失败 %s: %v", old, err)
		}
	}
	return nil
}
