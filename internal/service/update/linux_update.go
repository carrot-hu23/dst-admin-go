package update

import (
	"dst-admin-go/internal/pkg/utils/shellUtils"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/moddownload"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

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
	cleanupSteamDownloadCache(config)
	_, retryErr := shellUtils.Shell(updateCommand)
	if retryErr != nil {
		return retryErr
	}
	return u.repairAfterUpdate(clusterName)
}

func (u LinuxUpdate) repairAfterUpdate(clusterName string) error {
	if err := u.repair.Ensure(clusterName); err != nil {
		return fmt.Errorf("游戏已更新，但模组下载自动修复失败: %w", err)
	}
	return nil
}

func cleanupSteamDownloadCache(config dstConfig.DstConfig) {
	dstInstallDir := config.Force_install_dir
	if config.Beta == 1 {
		dstInstallDir += "-beta"
	}
	paths := []string{
		filepath.Join(dstInstallDir, "steamapps", "downloading"),
		filepath.Join(dstInstallDir, "steamapps", "temp"),
		filepath.Join(dstInstallDir, "steamapps", "appmanifest_343050.acf"),
	}
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			log.Println("清理 Steam 下载缓存失败", "path: ", path, "error: ", err)
		}
	}
}
