package dstConfig

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

const DstConfigPath = "dst_config"

type OneDstConfig struct {
	db            *gorm.DB
	dstConfigPath string
}

func NewOneDstConfig(db *gorm.DB) OneDstConfig {
	path := filepath.Join(config.Cfg.DataDir, DstConfigPath)
	return OneDstConfig{
		db:            db,
		dstConfigPath: path,
	}
}

func (o *OneDstConfig) kleiBasePath(config DstConfig) string {

	home, _ := os.UserHomeDir()

	persistentStorageRoot := config.Persistent_storage_root
	confDir := config.Conf_dir
	if persistentStorageRoot != "" {
		if confDir == "" {
			confDir = "DoNotStarveTogether"
		}
		kleiDstPath := filepath.Join(persistentStorageRoot, confDir)
		return kleiDstPath
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(
			home,
			"Documents",
			"klei",
			"DoNotStarveTogether",
		)
	}

	return filepath.Join(
		home,
		".klei",
		"DoNotStarveTogether",
	)
}

func (o *OneDstConfig) GetDstConfig(clusterName string) (DstConfig, error) {
	dstConfig := DstConfig{}

	//判断是否存在，不存在创建一个
	if !fileUtils.Exists(o.dstConfigPath) {
		if err := fileUtils.CreateFile(o.dstConfigPath); err != nil {
			return dstConfig, err
		}
	}
	data, err := fileUtils.ReadLnFile(o.dstConfigPath)
	if err != nil {
		return dstConfig, err
	}
	for _, value := range data {
		if value == "" {
			continue
		}
		// TODO 这里解析有问题，如果路径含有 steamcmd 就会存在问题
		if strings.Contains(value, "steamcmd=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Steamcmd = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "force_install_dir=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Force_install_dir = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "donot_starve_server_directory=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.DoNotStarveServerDirectory = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "persistent_storage_root=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Persistent_storage_root = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "cluster=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Cluster = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "backup=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Backup = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "mod_download_path=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Mod_download_path = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "bin=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				bin, _ := strconv.ParseInt(strings.Replace(s, "\\n", "", -1), 10, 64)
				dstConfig.Bin = int(bin)
			}
		}
		if strings.Contains(value, "beta=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				beta, _ := strconv.ParseInt(strings.Replace(s, "\\n", "", -1), 10, 64)
				dstConfig.Beta = int(beta)
			}
		}
		if strings.Contains(value, "ugc_directory=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Ugc_directory = strings.Replace(s, "\\n", "", -1)
			}
		}
		if strings.Contains(value, "conf_dir=") {
			split := strings.Split(value, "=")
			if len(split) > 1 {
				s := strings.TrimSpace(split[1])
				dstConfig.Conf_dir = strings.Replace(s, "\\n", "", -1)
			}
		}
	}
	// 设置默认值，与饥荒本体 -cluster 参数的默认值 "Cluster_1" 保持一致，
	// 方便直接迁移使用原版默认目录名的已有存档
	if dstConfig.Cluster == "" {
		dstConfig.Cluster = "Cluster_1"
	}
	if dstConfig.Backup == "" {
		defaultPath := filepath.Join(o.kleiBasePath(dstConfig), "backup")
		fileUtils.CreateDirIfNotExists(defaultPath)
		dstConfig.Backup = defaultPath
	}
	if dstConfig.Mod_download_path == "" {
		defaultPath := filepath.Join(o.kleiBasePath(dstConfig), "mod_config_download")
		fileUtils.CreateDirIfNotExists(defaultPath)
		dstConfig.Mod_download_path = defaultPath
	}
	if dstConfig.Bin == 0 {
		dstConfig.Bin = 32
	}
	dstConfig.ContainerMode = os.Getenv("DST_ADMIN_CONTAINER_MODE") == "true"
	dstConfig.FlPatchSupported = runtime.GOOS == "linux" && runtime.GOARCH == "amd64"
	return dstConfig, nil
}

func (o *OneDstConfig) SaveDstConfig(clusterName string, dstConfig DstConfig) error {
	oldDstConfig, err := o.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	if dstConfig.Steamcmd == "" {
		dstConfig.Steamcmd = oldDstConfig.Steamcmd
	}
	if dstConfig.Force_install_dir == "" {
		dstConfig.Force_install_dir = oldDstConfig.Force_install_dir
	}
	if dstConfig.Cluster == "" {
		dstConfig.Cluster = oldDstConfig.Cluster
	}
	if dstConfig.Backup == "" {
		dstConfig.Backup = oldDstConfig.Backup
	}
	if dstConfig.Mod_download_path == "" {
		dstConfig.Mod_download_path = oldDstConfig.Mod_download_path
	}

	err = fileUtils.WriterLnFile(o.dstConfigPath, []string{
		"steamcmd=" + dstConfig.Steamcmd,
		"force_install_dir=" + dstConfig.Force_install_dir,
		"donot_starve_server_directory=" + dstConfig.DoNotStarveServerDirectory,
		"ugc_directory=" + dstConfig.Ugc_directory,
		"conf_dir=" + dstConfig.Conf_dir,
		"persistent_storage_root=" + dstConfig.Persistent_storage_root,
		"cluster=" + dstConfig.Cluster,
		"backup=" + dstConfig.Backup,
		"mod_download_path=" + dstConfig.Mod_download_path,
		"bin=" + strconv.Itoa(dstConfig.Bin),
		"beta=" + strconv.Itoa(dstConfig.Beta),
	})
	return err
}
