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
		file, err := os.OpenFile(o.dstConfigPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if err != nil && !os.IsExist(err) {
			return dstConfig, err
		}
		if file != nil {
			if err := file.Close(); err != nil {
				return dstConfig, err
			}
		}
	}
	data, err := os.ReadFile(o.dstConfigPath)
	if err != nil {
		return dstConfig, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, raw, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value := strings.TrimSpace(raw)
		switch strings.TrimSpace(key) {
		case "steamcmd":
			dstConfig.Steamcmd = value
		case "force_install_dir":
			dstConfig.Force_install_dir = value
		case "donot_starve_server_directory":
			dstConfig.DoNotStarveServerDirectory = value
		case "persistent_storage_root":
			dstConfig.Persistent_storage_root = value
		case "cluster":
			dstConfig.Cluster = value
		case "backup":
			dstConfig.Backup = value
		case "mod_download_path":
			dstConfig.Mod_download_path = value
		case "bin":
			dstConfig.Bin, _ = strconv.Atoi(value)
		case "beta":
			dstConfig.Beta, _ = strconv.Atoi(value)
		case "ugc_directory":
			dstConfig.Ugc_directory = value
		case "conf_dir":
			dstConfig.Conf_dir = value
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
	if dstConfig.DoNotStarveServerDirectory == "" {
		dstConfig.DoNotStarveServerDirectory = oldDstConfig.DoNotStarveServerDirectory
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

	lines := []string{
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
	}
	return fileUtils.WriteAtomic(o.dstConfigPath, []byte(strings.Join(lines, "\n")+"\n"))
}
