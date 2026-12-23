package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dst-admin-go/internal/database"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/dstConfig"
	"gorm.io/gorm"
)

const snapshotPrefix = "(snapshot)"

func IsSnapshot(name, cluster string) bool {
	stamp, ok := strings.CutPrefix(name, snapshotPrefix)
	if !ok {
		return false
	}
	stamp, ok = strings.CutSuffix(stamp, "_"+cluster+".zip")
	if !ok {
		return false
	}
	_, err := time.Parse(timeLayout, stamp)
	return err == nil
}

func validSettings(s model.BackupSnapshot) bool {
	return (s.Enable == 0 || s.Enable == 1) && (s.IsCSave == 0 || s.IsCSave == 1) && s.Interval > 0 &&
		int64(s.Interval) <= int64((1<<63-1)/time.Minute) && s.MaxSnapshots > 0
}

// The previous, unscoped row did not identify a cluster. Never enable a new
// target implicitly, including when the panel switches to a different cluster.
func readSettings(cluster string) (model.BackupSnapshot, error) {
	var s model.BackupSnapshot
	if !validName(cluster) {
		return s, ErrInvalid
	}
	err := database.Db.Where("name = ?", cluster).First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.BackupSnapshot{Name: cluster, Interval: 36, MaxSnapshots: 6}, nil
	}
	if err == nil && !validSettings(s) {
		s.Enable, s.IsCSave, s.Interval, s.MaxSnapshots = 0, 0, 36, 6
	}
	return s, err
}

func (b *BackupService) SnapshotSettings(cluster string) (model.BackupSnapshot, error) {
	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	return readSettings(cluster)
}

func (b *BackupService) SaveSnapshotSettings(cluster string, input model.BackupSnapshot) (model.BackupSnapshot, error) {
	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	s, err := readSettings(cluster)
	if err != nil {
		return s, err
	}
	if !validSettings(input) {
		return s, fmt.Errorf("%w: 快照间隔和保留数量必须为正整数，开关必须为 0 或 1", ErrInvalid)
	}
	s.Enable, s.Interval, s.MaxSnapshots, s.IsCSave = input.Enable, input.Interval, input.MaxSnapshots, input.IsCSave
	if err = database.Db.Save(&s).Error; err != nil {
		return s, err
	}
	b.RescheduleSnapshots()
	return s, nil
}

// Wake the scheduler on a target change even when the old interval is hours long.
func (b *BackupService) RescheduleSnapshots() {
	select {
	case b.changed <- struct{}{}:
	default:
	}
}

// ScheduleBackupSnapshots blocks. Start it once with go backupService.ScheduleBackupSnapshots().
func (b *BackupService) ScheduleBackupSnapshots() {
	b.scheduleOnce.Do(func() {
		for {
			cfg, err := b.config("")
			var s model.BackupSnapshot
			if err == nil {
				s, err = b.SnapshotSettings(cfg.Cluster)
			}
			delay := time.Minute
			enabled := err == nil && s.Enable == 1
			if err != nil {
				log.Printf("读取快照设置失败: %v", err)
			}
			if enabled {
				delay = time.Duration(s.Interval) * time.Minute
			}
			timer := time.NewTimer(delay)
			select {
			case <-b.changed:
				timer.Stop()
			case <-timer.C:
				if enabled {
					b.runSnapshot(s, cfg)
				}
			}
		}
	})
}

func (b *BackupService) runSnapshot(expected model.BackupSnapshot, target dstConfig.DstConfig) {
	defer func() {
		if failure := recover(); failure != nil {
			log.Printf("快照任务异常: %v", failure)
		}
	}()
	err := b.WithArchiveLock(func() error {
		cfg, err := b.config(expected.Name)
		if err != nil {
			return err
		}
		if cfg.Backup != target.Backup || cfg.Persistent_storage_root != target.Persistent_storage_root || cfg.Conf_dir != target.Conf_dir {
			return nil
		}
		s, err := b.SnapshotSettings(cfg.Cluster)
		if err != nil || s.Enable != 1 || !s.UpdatedAt.Equal(expected.UpdatedAt) {
			return err
		}
		name := snapshotPrefix + b.GenGameBackUpName(cfg.Cluster)
		src, err := b.clusterPath(cfg.Cluster)
		if err != nil {
			return err
		}
		if _, err := validateCluster(src); err != nil {
			return err
		}
		if err := b.createLocked(cfg, src, name, s.IsCSave == 1); err != nil {
			return err
		}
		active, err := b.config(cfg.Cluster)
		if err != nil {
			return err
		}
		if active != cfg {
			return fmt.Errorf("%w: 快照期间集群配置已变更，跳过清理", ErrConflict)
		}
		b.settingsMu.Lock()
		defer b.settingsMu.Unlock()
		latest, err := readSettings(cfg.Cluster)
		if err != nil {
			return err
		}
		// A settings change while compressing cancels pruning on this run.
		prune := latest.Enable == 1 && latest.UpdatedAt.Equal(s.UpdatedAt)
		return recordSnapshot(latest, cfg.Backup, name, prune)
	})
	if err != nil {
		log.Printf("快照任务失败: %v", err)
	}
}

type managedSnapshot struct {
	Directory string
	Name      string
	Size      int64
	Modified  int64
}

func identifySnapshot(dir, name string) (managedSnapshot, error) {
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return managedSnapshot{}, err
	}
	if !info.Mode().IsRegular() {
		return managedSnapshot{}, ErrInvalid
	}
	return managedSnapshot{Directory: dir, Name: name, Size: info.Size(), Modified: info.ModTime().UnixNano()}, nil
}

// A filename prefix alone never grants permission to delete a backup.
func recordSnapshot(s model.BackupSnapshot, dir, name string, prune bool) error {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	current, err := identifySnapshot(dir, name)
	if err != nil {
		return err
	}
	var previous []managedSnapshot
	if s.Managed != "" {
		if err := json.Unmarshal([]byte(s.Managed), &previous); err != nil {
			return err
		}
	}
	keep := []managedSnapshot{current}
	seen := map[string]bool{name: true}
	var failures error
	for _, old := range previous {
		if old.Directory != dir || seen[old.Name] || !IsSnapshot(old.Name, s.Name) {
			continue
		}
		seen[old.Name] = true
		actual, err := identifySnapshot(dir, old.Name)
		if os.IsNotExist(err) || errors.Is(err, ErrInvalid) || err == nil && actual != old {
			continue
		}
		if err != nil {
			return err
		}
		if prune && len(keep) >= s.MaxSnapshots {
			if err := os.Remove(filepath.Join(dir, old.Name)); err == nil {
				continue
			} else {
				failures = errors.Join(failures, err)
			}
		}
		keep = append(keep, old)
	}
	data, err := json.Marshal(keep)
	if err != nil {
		return err
	}
	err = database.Db.Model(&s).UpdateColumn("managed", string(data)).Error
	return errors.Join(failures, err)
}
