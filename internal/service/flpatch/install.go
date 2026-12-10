package flpatch

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Install accepts the library, public configuration, and ancillary text files at
// ZIP root or in fl_server_patch/. Only the library and configuration are installed.
// Archive filenames never become destination paths.
func (s *Service) Install(clusterName string, reader io.ReaderAt, size int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, dir, err := s.paths(clusterName)
	if err != nil {
		return "", err
	}
	if size <= 0 || size > MaxUpload {
		return "", fmt.Errorf("ZIP 包不能超过 64 MiB")
	}
	zr, err := zip.NewReader(reader, size)
	if err != nil {
		return "", fmt.Errorf("无效的 ZIP 文件")
	}
	if len(zr.File) > 16 {
		return "", fmt.Errorf("ZIP 文件条目过多")
	}
	files := map[string][]byte{}
	for _, item := range zr.File {
		name := item.Name
		if strings.Contains(name, "..") || strings.ContainsAny(name, "\\:") || strings.HasPrefix(name, "/") || path.Clean(strings.TrimSuffix(name, "/")) != strings.TrimSuffix(name, "/") {
			return "", fmt.Errorf("ZIP 路径不允许")
		}
		if item.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("ZIP 不允许符号链接")
		}
		if item.FileInfo().IsDir() {
			if name != "fl_server_patch/" {
				return "", fmt.Errorf("ZIP 目录不允许")
			}
			continue
		}
		if !item.Mode().IsRegular() {
			return "", fmt.Errorf("ZIP 只允许普通文件")
		}
		name = strings.TrimPrefix(name, "fl_server_patch/")
		limit := int64(128 * 1024)
		switch name {
		case libraryName:
			limit = MaxUpload
		case configName, cpuName:
		default:
			if strings.Contains(name, "/") {
				return "", fmt.Errorf("ZIP 包含不支持的文件：%s", item.Name)
			}
			switch strings.ToLower(path.Ext(name)) {
			case ".md", ".txt", ".log":
				continue // Ancillary files are never opened, decompressed, or installed.
			default:
				return "", fmt.Errorf("ZIP 包含不支持的文件：%s", item.Name)
			}
		}
		if _, exists := files[name]; exists {
			return "", fmt.Errorf("ZIP 文件重复：%s", name)
		}
		if item.UncompressedSize64 > uint64(limit) {
			return "", fmt.Errorf("ZIP 文件过大：%s", name)
		}
		f, err := item.Open()
		if err != nil {
			return "", err
		}
		data, readErr := io.ReadAll(io.LimitReader(f, limit+1))
		f.Close()
		if readErr != nil || int64(len(data)) > limit {
			return "", fmt.Errorf("无法读取 ZIP 文件：%s", name)
		}
		files[name] = data
	}
	library, ok := files[libraryName]
	if !ok {
		return "", fmt.Errorf("ZIP 缺少 %s", libraryName)
	}
	if data, ok := files[cpuName]; ok && !validText(string(data)) {
		return "", fmt.Errorf("CPU 配置文本无效")
	}
	if err = ensureDir(dir); err != nil {
		return "", err
	}
	staged, err := os.CreateTemp(dir, ".fl-library-*")
	if err != nil {
		return "", err
	}
	stagedPath := staged.Name()
	defer os.Remove(stagedPath)
	_, err = staged.Write(library)
	closeErr := staged.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	version, err := libraryVersion(stagedPath)
	if err != nil {
		return "", fmt.Errorf("补丁库无效：%w", err)
	}
	metadata, err := libraryMetadata(stagedPath)
	if err != nil {
		return "", err
	}
	configText := metadata.DefaultConfig
	if data, ok := files[configName]; ok {
		configText = string(data)
	}
	if metadata.Source == "patch" {
		if _, err = validateConfig(configText, metadata); err != nil {
			return "", err
		}
	} else if !validText(configText) {
		return "", fmt.Errorf("主配置必须是 UTF-8 文本，且不超过 128 KiB")
	}
	// Upgrades preserve the machine's existing configuration and CPU plan.
	for _, name := range []string{configName, cpuName} {
		if _, err = os.Lstat(filepath.Join(dir, name)); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", err
		}
		data, exists := files[name]
		if name == configName {
			_, supplied := files[configName]
			data, exists = []byte(configText), supplied || metadata.Source == "patch"
		}
		if exists {
			if err = writeAtomic(filepath.Join(dir, name), data); err != nil {
				return "", err
			}
		}
	}
	if err = os.Rename(stagedPath, filepath.Join(dir, libraryName)); err != nil {
		return "", err
	}
	return version, nil
}
