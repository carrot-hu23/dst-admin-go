package flpatch

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dst-admin-go/internal/service/dstConfig"
)

// LaunchSettings controls FL from the selected startup mode. LuaJIT keeps its
// existing launcher and environment in both mode 100 and mode 200.
func (s *Service) LaunchSettings(clusterName string) (managed bool, enabled bool, env []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		c, err := s.config.GetDstConfig(clusterName)
		if err != nil {
			return false, false, nil, err
		}
		if dstConfig.PerformancePatchEnabled(c.Bin) {
			return false, false, nil, fmt.Errorf("性能补丁仅支持 Linux x86-64")
		}
		return false, false, nil, nil
	}
	c, dir, err := s.paths(clusterName)
	if err != nil {
		return false, false, nil, err
	}
	enabled = dstConfig.PerformancePatchEnabled(c.Bin)
	if enabled {
		if strings.ContainsAny(dir, " :\t\r\n") {
			return true, false, nil, fmt.Errorf("补丁路径不能包含空白或冒号")
		}
		if _, err = libraryVersion(filepath.Join(dir, libraryName)); err != nil {
			return true, false, nil, err
		}
		if err = checkGame(dir); err != nil {
			return true, false, nil, err
		}
		if err = checkConfig(dir); err != nil {
			return true, false, nil, err
		}
	}
	preloads := []string{}
	if enabled {
		preloads = append(preloads, filepath.Join(dir, libraryName))
	}
	for _, entry := range strings.FieldsFunc(os.Getenv("LD_PRELOAD"), func(c rune) bool { return c == ':' || c == ' ' }) {
		if filepath.Base(entry) != libraryName {
			preloads = append(preloads, entry)
		}
	}
	// These entries are passed to `env` inside screen, not to screen itself.
	env = []string{"-u", "FL_SERVER_PATCH_ENABLED", "-u", "FL_SERVER_PATCH_CONFIG"}
	env = append(env, "LD_PRELOAD="+strings.Join(preloads, ":"))
	if enabled {
		env = append(env, "FL_SERVER_PATCH_CONFIG="+filepath.Join(dir, configName))
	} else {
		env = append(env, "FL_SERVER_PATCH_ENABLED=0")
	}
	if base := dstConfig.BaseBin(c.Bin); base == 64 || base == 100 {
		libDir := filepath.Join(filepath.Dir(dir), "lib64")
		if value := os.Getenv("LD_LIBRARY_PATH"); value != "" {
			libDir += ":" + value
		}
		env = append(env, "LD_LIBRARY_PATH="+libDir)
	}
	return true, enabled, env, nil
}
