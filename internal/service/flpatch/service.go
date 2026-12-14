package flpatch

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"dst-admin-go/internal/service/dstConfig"
)

const (
	libraryName = "fl_server_patch.so"
	configName  = "fl_server_patch.conf"
	cpuName     = "fl_server_patch_cpu.conf"
	MaxUpload   = 64 << 20
)

type Service struct {
	config dstConfig.Config
	mu     sync.Mutex
}

func NewService(config dstConfig.Config) *Service { return &Service{config: config} }

type Process struct {
	PID    int    `json:"pid"`
	Shard  string `json:"shard"`
	Loaded bool   `json:"loaded"`
}
type Status struct {
	Supported      bool              `json:"supported"`
	Reason         string            `json:"reason"`
	Installed      bool              `json:"installed"`
	Enabled        bool              `json:"enabled"`
	Managed        bool              `json:"managed"`
	Version        string            `json:"version"`
	Directory      string            `json:"directory"`
	Bin            int               `json:"bin"`
	Config         string            `json:"config"`
	DefaultConfig  string            `json:"default_config"`
	DefaultVersion string            `json:"default_version"`
	MetadataSource string            `json:"metadata_source"`
	Aliases        map[string]string `json:"aliases"`
	CPUConfig      string            `json:"cpu_config"`
	ConfigError    string            `json:"config_error"`
	Schema         []Field           `json:"schema"`
	Processes      []Process         `json:"processes"`
	ProcessError   string            `json:"process_error"`
	ConfigExists   bool              `json:"config_exists"`
}

func (s *Service) paths(clusterName string) (dstConfig.DstConfig, string, error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return dstConfig.DstConfig{}, "", fmt.Errorf("补丁仅支持 Linux x86-64")
	}
	c, err := s.config.GetDstConfig(clusterName)
	if err != nil {
		return c, "", err
	}
	if c.Force_install_dir == "" {
		return c, "", fmt.Errorf("请先配置游戏安装目录")
	}
	root := c.Force_install_dir
	if c.Beta == 1 {
		root += "-beta"
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return c, "", err
	}
	return c, filepath.Join(root, "bin64", "fl_server_patch"), nil
}

func readLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("文件类型或大小不允许")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("文件超过大小限制")
	}
	return data, err
}

func libraryVersion(path string) (string, error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != elf.EM_X86_64 || f.Type != elf.ET_DYN {
		return "", fmt.Errorf("需要 Linux x86-64 ELF 共享库")
	}
	section := f.Section(".fl_patch_version")
	if section == nil || section.Size == 0 || section.Size > 256 {
		return "", fmt.Errorf("缺少补丁版本信息 .fl_patch_version")
	}
	data, err := section.Data()
	if err != nil {
		return "", err
	}
	version := strings.TrimRight(string(data), "\x00\r\n")
	if version == "" {
		return "", fmt.Errorf("补丁版本信息为空")
	}
	for _, c := range version {
		if c < 32 || c > 126 {
			return "", fmt.Errorf("补丁版本信息无效")
		}
	}
	return version, nil
}

func mainConfig(dir string, metadata Metadata) (string, bool, error) {
	data, err := readLimited(filepath.Join(dir, configName), 128*1024)
	if errors.Is(err, os.ErrNotExist) {
		return metadata.DefaultConfig, false, nil
	}
	return string(data), err == nil, err
}

// DirectConnectHost reads the saved migration settings without scanning running worlds.
func (s *Service) DirectConnectHost(clusterName string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	config, dir, err := s.paths(clusterName)
	if err != nil || !dstConfig.PerformancePatchEnabled(config.Bin) {
		return ""
	}
	metadata, err := libraryMetadata(filepath.Join(dir, libraryName))
	if err != nil || metadata.Source != "patch" {
		return ""
	}
	text, _, err := mainConfig(dir, metadata)
	if err != nil {
		return ""
	}
	values, err := validateConfig(text, metadata)
	if err != nil {
		return ""
	}
	for _, field := range metadata.Schema {
		if _, set := values[field.Key]; !set {
			values[field.Key] = field.Default
		}
	}
	host := values["migration_host"]
	if boolValue(values, "migration_force_direct", false) && validHost(host) {
		return host
	}
	return ""
}

func (s *Service) Get(clusterName string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := Status{Schema: []Field{}, Processes: []Process{}, MetadataSource: "none"}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		result.Reason = "补丁仅支持 Linux x86-64"
		return result, nil
	}
	result.Supported = true
	c, dir, err := s.paths(clusterName)
	if err != nil {
		return result, err
	}
	result.Directory, result.Bin = dir, c.Bin
	// The startup mode is the single source of truth for FL loading.
	result.Managed = true
	result.Enabled = dstConfig.PerformancePatchEnabled(c.Bin)
	version, err := libraryVersion(filepath.Join(dir, libraryName))
	if err == nil {
		result.Installed, result.Version = true, version
	} else if !errors.Is(err, os.ErrNotExist) {
		result.Reason = "库不可用：" + err.Error()
	}
	metadata, metadataErr := libraryMetadata(filepath.Join(dir, libraryName))
	if metadataErr != nil {
		result.ConfigError = metadataErr.Error()
		return result, nil
	}
	if metadata.Source != "patch" {
		return result, nil
	}
	result.Schema, result.Aliases = metadata.Schema, metadata.Aliases
	result.DefaultConfig = metadata.DefaultConfig
	result.MetadataSource = metadata.Source
	if metadata.Source == "patch" {
		result.DefaultVersion = result.Version
	}
	result.Config, result.ConfigExists, err = mainConfig(dir, metadata)
	if err != nil {
		return result, err
	}
	_, err = validateConfig(result.Config, metadata)
	if err != nil {
		result.ConfigError = err.Error()
	}
	data, err := readLimited(filepath.Join(dir, cpuName), 128*1024)
	if err == nil {
		result.CPUConfig = string(data)
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	result.Processes, err = runningProcesses(c.Cluster, dir)
	if err != nil {
		result.ProcessError = "无法读取完整进程加载状态：" + err.Error()
	}
	return result, nil
}

// Only fixed filenames are written. Rename publishes new files without
// truncating the inode that a running game process may still have mapped.
func writeAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".fl-patch-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func ensureDir(dir string) error {
	return os.MkdirAll(dir, 0700)
}

func (s *Service) SetEnabled(clusterName string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, dir, err := s.paths(clusterName)
	if err != nil {
		return err
	}
	if enabled {
		metadata, err := libraryMetadata(filepath.Join(dir, libraryName))
		if err != nil {
			return err
		}
		if metadata.Source != "patch" {
			return fmt.Errorf("补丁未提供配置元数据，请先更新补丁")
		}
		base := dstConfig.BaseBin(c.Bin)
		if base != 64 && base != 100 {
			return fmt.Errorf("请先将游戏运行版本设为 Linux 64 位")
		}
		if strings.ContainsAny(dir, " :\t\r\n") {
			return fmt.Errorf("补丁路径不能包含空白或冒号")
		}
		if _, err = libraryVersion(filepath.Join(dir, libraryName)); err != nil {
			return fmt.Errorf("请先安装有效补丁：%w", err)
		}
		if err = checkGame(dir); err != nil {
			return err
		}
		if err = checkConfig(dir); err != nil {
			return err
		}
	}
	base := dstConfig.BaseBin(c.Bin)
	if enabled {
		if base == 100 {
			c.Bin = dstConfig.BinLuaJITWithPatch
		} else {
			c.Bin = dstConfig.Bin64WithPatch
		}
	} else {
		c.Bin = base
	}
	return s.config.SaveDstConfig(clusterName, c)
}

func checkConfig(dir string) error {
	metadata, err := libraryMetadata(filepath.Join(dir, libraryName))
	if err != nil {
		return err
	}
	if metadata.Source != "patch" {
		return nil // Legacy libraries validate their existing config at startup.
	}
	data, err := readLimited(filepath.Join(dir, configName), 128*1024)
	if err != nil {
		return fmt.Errorf("请先保存补丁配置：%w", err)
	}
	values, err := validateConfig(string(data), metadata)
	if err != nil {
		return err
	}
	if boolValue(values, "cpu_affinity", false) {
		cpu, err := readLimited(filepath.Join(dir, cpuName), 128*1024)
		if err != nil || strings.TrimSpace(string(cpu)) == "" {
			return fmt.Errorf("开启 CPU 绑定前请先填写 CPU 配置")
		}
	}
	return nil
}

func checkGame(dir string) error {
	info, err := os.Stat(filepath.Join(filepath.Dir(dir), "dontstarve_dedicated_server_nullrenderer_x64"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("官方 Linux 64 位专服程序不存在或不可执行")
	}
	return nil
}

func (s *Service) SaveConfig(clusterName, configText string, cpuText *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, dir, err := s.paths(clusterName)
	if err != nil {
		return err
	}
	metadata, err := libraryMetadata(filepath.Join(dir, libraryName))
	if err != nil {
		return err
	}
	if metadata.Source != "patch" {
		return fmt.Errorf("补丁未提供配置元数据，请先更新补丁")
	}
	values, err := validateConfig(configText, metadata)
	if err != nil {
		return err
	}
	if cpuText != nil && !validText(*cpuText) {
		return fmt.Errorf("CPU 配置必须是 UTF-8 文本，且不超过 128 KiB")
	}
	if boolValue(values, "cpu_affinity", false) {
		cpu, err := readLimited(filepath.Join(dir, cpuName), 128*1024)
		if cpuText != nil {
			cpu, err = []byte(*cpuText), nil
		}
		if err != nil || strings.TrimSpace(string(cpu)) == "" {
			return fmt.Errorf("开启 CPU 绑定前请先填写 CPU 配置")
		}
	}
	if err = ensureDir(dir); err != nil {
		return err
	}
	if cpuText != nil {
		if err = writeAtomic(filepath.Join(dir, cpuName), []byte(*cpuText)); err != nil {
			return err
		}
	}
	return writeAtomic(filepath.Join(dir, configName), []byte(configText))
}

func runningProcesses(cluster, dir string) ([]Process, error) {
	result := []Process{}
	libraryPath := filepath.Join(dir, libraryName)
	if resolved, err := filepath.EvalSymlinks(libraryPath); err == nil {
		libraryPath = resolved
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return result, err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if len(args) == 0 {
			continue
		}
		switch filepath.Base(args[0]) {
		case "dontstarve_dedicated_server_nullrenderer_x64", "dontstarve_dedicated_server_nullrenderer_x64_luajit":
		default:
			continue
		}
		getArg := func(key string) string {
			for i := 1; i+1 < len(args); i++ {
				if args[i] == key {
					return args[i+1]
				}
			}
			return ""
		}
		if getArg("-cluster") != cluster {
			continue
		}
		maps, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "maps"))
		if err != nil {
			return result, err
		}
		loaded := false
		for _, line := range strings.Split(string(maps), "\n") {
			parts := strings.Fields(line)
			if len(parts) >= 6 && parts[5] == libraryPath {
				loaded = true
				break
			}
		}
		result = append(result, Process{PID: pid, Shard: getArg("-shard"), Loaded: loaded})
	}
	return result, nil
}
