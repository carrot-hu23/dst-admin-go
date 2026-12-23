package backup

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"dst-admin-go/internal/pkg/utils/zip"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
)

var (
	ErrInvalid  = errors.New("备份参数无效")
	ErrConflict = errors.New("无法执行备份操作")
)

type BackupService struct {
	archive      *archive.PathResolver
	dstConfig    dstConfig.Config
	gameProcess  game.Process
	settingsMu   sync.Mutex
	changed      chan struct{}
	scheduleOnce sync.Once
}

type BackupInfo struct {
	FileName   string    `json:"fileName"`
	FileSize   int64     `json:"fileSize"`
	CreateTime time.Time `json:"createTime"`
	Time       int64     `json:"time"`
}

func NewBackupService(archive *archive.PathResolver, dstConfig dstConfig.Config, gameProcess game.Process) *BackupService {
	return &BackupService{archive: archive, dstConfig: dstConfig, gameProcess: gameProcess, changed: make(chan struct{}, 1)}
}

// WithArchiveLock serializes operations on the live archive. Callbacks must not re-enter the lock.
func (b *BackupService) WithArchiveLock(fn func() error) error {
	b.archive.ArchiveMu.Lock()
	defer b.archive.ArchiveMu.Unlock()
	return fn()
}

func validName(name string) bool {
	return strings.TrimSpace(name) != "" && name != "." && filepath.IsLocal(name) && !strings.ContainsAny(name, "/\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func isZipBackupName(name string) bool {
	return validName(name) && strings.EqualFold(filepath.Ext(name), ".zip") && strings.TrimSpace(name[:len(name)-4]) != ""
}

func (b *BackupService) config(cluster string) (dstConfig.DstConfig, error) {
	cfg, err := b.dstConfig.GetDstConfig(cluster)
	if err != nil {
		return cfg, err
	}
	if !validName(cfg.Cluster) || strings.TrimSpace(cfg.Backup) == "" || cluster != "" && cfg.Cluster != cluster {
		return cfg, fmt.Errorf("%w: 请检查当前集群及备份目录配置", ErrConflict)
	}
	return cfg, nil
}

// PathResolver currently panics on a config read error. Cron callers have no
// HTTP recovery middleware, so translate that failure at the resolver boundary.
func (b *BackupService) clusterPath(cluster string) (path string, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("读取集群路径失败: %v", failure)
		}
	}()
	return b.archive.ClusterPath(cluster), nil
}

func backupFile(dir, name string) (string, error) {
	if !isZipBackupName(name) {
		return "", fmt.Errorf("%w: 请指定 ZIP 文件名", ErrInvalid)
	}
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: 只允许操作普通 ZIP 文件", ErrInvalid)
	}
	return path, nil
}

func newBackupPath(dir, name string) (string, error) {
	if !isZipBackupName(name) {
		return "", fmt.Errorf("%w: 请指定 ZIP 文件名", ErrInvalid)
	}
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("%w: 同名备份已存在 %s", ErrConflict, name)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return path, nil
}

func (b *BackupService) GetBackupList(cluster string) ([]BackupInfo, error) {
	cfg, err := b.config(cluster)
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(cfg.Backup)
	if err != nil {
		return nil, err
	}
	list := []BackupInfo{}
	for _, file := range files {
		if !isZipBackupName(file.Name()) || !file.Type().IsRegular() {
			continue
		}
		info, err := file.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		list = append(list, BackupInfo{FileName: info.Name(), FileSize: info.Size(), CreateTime: info.ModTime(), Time: info.ModTime().Unix()})
	}
	return list, nil
}

func (b *BackupService) RenameBackup(cluster, name, newName string) error {
	return b.WithArchiveLock(func() error {
		cfg, err := b.config(cluster)
		if err != nil {
			return err
		}
		src, err := backupFile(cfg.Backup, name)
		if err != nil {
			return err
		}
		if name == newName {
			return nil
		}
		dst, err := newBackupPath(cfg.Backup, newName)
		if err != nil {
			return err
		}
		return zip.Publish(src, dst)
	})
}

func (b *BackupService) DeleteBackup(cluster string, names []string) error {
	return b.WithArchiveLock(func() error {
		if len(names) == 0 {
			return ErrInvalid
		}
		cfg, err := b.config(cluster)
		if err != nil {
			return err
		}
		paths := make([]string, 0, len(names))
		seen := make(map[string]bool)
		for _, name := range names {
			path, err := backupFile(cfg.Backup, name)
			if err != nil {
				return err
			}
			if seen[path] {
				return fmt.Errorf("%w: 重复的文件名", ErrInvalid)
			}
			seen[path] = true
			paths = append(paths, path)
		}
		for i, path := range paths {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("已删除 %d 个备份，删除 %s 失败: %w", i, names[i], err)
			}
		}
		return nil
	})
}

const timeLayout = "2006年01月02日15点04分05秒"

func (b *BackupService) GenGameBackUpName(cluster string) string {
	return time.Now().Format(timeLayout) + "_" + cluster + ".zip"
}

// CreateBackup also serves the existing cron strategy, which ignores the return value.
func (b *BackupService) CreateBackup(cluster, name string) error {
	err := b.WithArchiveLock(func() error {
		cfg, err := b.config(cluster)
		if err != nil {
			return err
		}
		if name == "" {
			name = b.GenGameBackUpName(cfg.Cluster)
		}
		src, err := b.clusterPath(cfg.Cluster)
		if err != nil {
			return err
		}
		return b.createLocked(cfg, src, name, true)
	})
	if err != nil {
		log.Printf("创建备份失败: %v", err)
	}
	return err
}

func (b *BackupService) createLocked(cfg dstConfig.DstConfig, src, name string, save bool) error {
	if err := checkDirectories(src, cfg.Backup); err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.Backup, 0755); err != nil {
		return err
	}
	dst, err := newBackupPath(cfg.Backup, name)
	if err != nil {
		return err
	}
	if save {
		running, err := b.gameProcess.Status(cfg.Cluster, "Master")
		if err != nil {
			return fmt.Errorf("读取主世界状态失败: %w", err)
		}
		if running {
			if err := b.gameProcess.Command(cfg.Cluster, "Master", "c_save()"); err != nil {
				return fmt.Errorf("发送存档命令失败: %w", err)
			}
			time.Sleep(2 * time.Second)
		}
	}
	return zip.Zip(src, dst)
}
