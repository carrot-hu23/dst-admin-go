package update

import (
	"dst-admin-go/internal/service/dstConfig"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type WindowUpdate struct {
	dstConfig dstConfig.Config
}

func NewWindowUpdate(dstConfig dstConfig.Config) *WindowUpdate {
	return &WindowUpdate{
		dstConfig: dstConfig,
	}
}

func (u WindowUpdate) Update(clusterName string) error {
	config, err := u.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	if strings.TrimSpace(config.Steamcmd) == "" || strings.TrimSpace(config.InstallDir()) == "" {
		return errors.New("未配置 SteamCMD 或游戏安装目录")
	}
	steam, err := filepath.Abs(config.Steamcmd)
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(config.InstallDir())
	if err != nil {
		return err
	}
	args := []string{"+force_install_dir", dir, "+login", "anonymous", "+app_update", "343050"}
	if config.Beta == 1 {
		args = append(args, "-beta", "updatebeta")
	}
	args = append(args, "validate", "+quit")
	// Wait for SteamCMD itself so cleanup and a second update cannot overlap.
	cmd := exec.Command(filepath.Join(steam, "steamcmd.exe"), args...)
	cmd.Dir = steam
	log.Println("正在更新游戏", "cluster:", clusterName)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("SteamCMD 更新失败: %w", err)
	}
	if !strings.Contains(strings.ToLower(string(output)), "success! app '343050'") {
		return errors.New("SteamCMD 未确认饥荒服务端更新成功")
	}
	data, err := os.ReadFile(filepath.Join(dir, "version.txt"))
	if err != nil {
		return fmt.Errorf("无法读取更新后的游戏版本: %w", err)
	}
	version, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || version <= 0 {
		return errors.New("更新后的游戏版本无效")
	}
	log.Println("游戏更新完成", clusterName, version)
	return nil
}
