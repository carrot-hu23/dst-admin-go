package moddownload

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"dst-admin-go/internal/service/dstConfig"
)

// Service is shared by manual repair, game updates and world starts.
type Service struct {
	config dstConfig.Config
	marker string
	mu     sync.Mutex
}

func NewService(config dstConfig.Config, dataDir string) *Service {
	return &Service{config: config, marker: filepath.Join(dataDir, "mod-download-repair.enabled")}
}

// Repair opts in to future automatic repairs only after both libraries are copied.
func (s *Service) Repair(clusterName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if runtime.GOOS != "linux" {
		return fmt.Errorf("修复模组下载仅支持 Linux")
	}
	if err := s.replace(clusterName, true); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.marker), 0755); err != nil {
		return fmt.Errorf("修复完成，但保存自动修复状态失败: %w", err)
	}
	if err := os.WriteFile(s.marker, []byte("enabled\n"), 0600); err != nil {
		return fmt.Errorf("修复完成，但保存自动修复状态失败: %w", err)
	}
	return nil
}

// Ensure checks on each start/update; identical files are left untouched.
// The marker lives in panel data, so updates and panel restarts preserve opt-in.
func (s *Service) Ensure(clusterName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if runtime.GOOS != "linux" {
		return nil
	}
	data, err := os.ReadFile(s.marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取模组下载自动修复状态失败: %w", err)
	}
	if string(data) != "enabled\n" {
		return fmt.Errorf("模组下载自动修复状态无效，请重新执行修复")
	}
	return s.replace(clusterName, false)
}

func (s *Service) replace(clusterName string, force bool) error {
	config, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	if strings.TrimSpace(config.Steamcmd) == "" || strings.TrimSpace(config.Force_install_dir) == "" {
		return fmt.Errorf("请先配置 SteamCMD 和游戏安装目录")
	}
	installDir := config.Force_install_dir
	if config.Beta == 1 {
		installDir += "-beta"
	}
	type library struct {
		source, target, staged string
	}
	libs := []library{
		{source: filepath.Join(config.Steamcmd, "linux32", "steamclient.so"), target: filepath.Join(installDir, "bin", "steamclient.so")},
		{source: filepath.Join(config.Steamcmd, "linux64", "steamclient.so"), target: filepath.Join(installDir, "bin64", "steamclient.so")},
	}
	defer func() {
		for _, lib := range libs {
			if lib.staged != "" {
				os.Remove(lib.staged)
			}
		}
	}()
	// Stage both architectures before overwriting either target.
	for i := range libs {
		lib := &libs[i]
		if err := stageLibrary(lib.source, lib.target, force, &lib.staged); err != nil {
			return fmt.Errorf("准备修复 %s 失败: %w", lib.target, err)
		}
	}
	for _, lib := range libs {
		if lib.staged == "" {
			continue
		}
		// Rename avoids truncating a library mapped by a running world.
		if err := os.Rename(lib.staged, lib.target); err != nil {
			return fmt.Errorf("替换 %s 失败: %w", lib.target, err)
		}
		log.Printf("修复模组下载: %s -> %s", lib.source, lib.target)
	}
	return nil
}

func stageLibrary(source, target string, force bool, staged *string) error {
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return fmt.Errorf("%s 必须是非空普通文件", source)
	}
	dir, err := os.Stat(filepath.Dir(target))
	if err != nil {
		return err
	}
	if !dir.IsDir() {
		return fmt.Errorf("目标目录无效")
	}
	if !force {
		same, err := sameContent(src, target, info.Size())
		if err != nil {
			return err
		}
		if same {
			return nil
		}
		if _, err := src.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".steamclient-*")
	if err != nil {
		return err
	}
	*staged = tmp.Name()
	_, copyErr := io.Copy(tmp, src)
	modeErr := tmp.Chmod(info.Mode().Perm())
	closeErr := tmp.Close()
	return errors.Join(copyErr, modeErr, closeErr)
}

func sameContent(src *os.File, target string, size int64) (bool, error) {
	dst, err := os.Open(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dst.Close()
	info, err := dst.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s 必须是普通文件", target)
	}
	if info.Size() != size {
		return false, nil
	}
	a, b := make([]byte, 64*1024), make([]byte, 64*1024)
	for size > 0 {
		n := int64(len(a))
		if size < n {
			n = size
		}
		if _, err := io.ReadFull(src, a[:n]); err != nil {
			return false, err
		}
		if _, err := io.ReadFull(dst, b[:n]); err != nil {
			return false, err
		}
		if !bytes.Equal(a[:n], b[:n]) {
			return false, nil
		}
		size -= n
	}
	return true, nil
}
