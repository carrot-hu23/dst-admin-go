package update

import (
	"dst-admin-go/internal/pkg/utils/shellUtils"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/moddownload"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// ErrPostUpdateRepair means SteamCMD completed but the launch prerequisite failed.
var ErrPostUpdateRepair = errors.New("游戏已更新，但模组下载自动修复失败")

type LinuxUpdate struct {
	dstConfig dstConfig.Config
	repair    *moddownload.Service
}

func NewLinuxUpdate(dstConfig dstConfig.Config, repair *moddownload.Service) *LinuxUpdate {
	return &LinuxUpdate{
		dstConfig: dstConfig,
		repair:    repair,
	}
}

func (u LinuxUpdate) Update(clusterName string) error {
	config, err := u.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	updateCommand, err := LinuxUpdateCommand(config)
	if err != nil {
		return err
	}
	log.Println("正在更新游戏", "cluster: ", clusterName, "command: ", updateCommand)
	_, err = shellUtils.Shell(updateCommand)
	if err == nil {
		return u.repairAfterUpdate(clusterName)
	}

	log.Println("更新游戏失败，清理 Steam 下载缓存后重试一次", "cluster: ", clusterName, "error: ", err)
	if err := cleanupSteamDownloadCache(config); err != nil {
		return err
	}
	_, retryErr := shellUtils.Shell(updateCommand)
	if retryErr != nil {
		return retryErr
	}
	return u.repairAfterUpdate(clusterName)
}

func (u LinuxUpdate) repairAfterUpdate(clusterName string) error {
	if err := u.repair.Ensure(clusterName); err != nil {
		return fmt.Errorf("%w: %w", ErrPostUpdateRepair, err)
	}
	return nil
}

func cleanupSteamDownloadCache(config dstConfig.DstConfig) error {
	dir := config.InstallDir()
	if !filepath.IsAbs(dir) || filepath.Dir(filepath.Clean(dir)) == filepath.Clean(dir) {
		return fmt.Errorf("无效的游戏安装目录")
	}
	steam := filepath.Join(dir, "steamapps")
	for _, part := range []string{"downloading", "temp"} {
		if err := os.RemoveAll(filepath.Join(steam, part, "343050")); err != nil {
			return err
		}
	}
	if err := os.Remove(filepath.Join(steam, "appmanifest_343050.acf")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
