package archive

import (
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/dstConfig"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RestartJournal is runtime state of one live save and is never restored.
const RestartJournal = ".dst-admin-restarts.json"

type PathResolver struct {
	// ArchiveMu guards live archive changes, including operations that initialize missing files.
	ArchiveMu   sync.Mutex
	replacement atomic.Uint64
	homePath    string
	dstConfig   dstConfig.Config
}

// Called under ArchiveMu. An unsuccessful attempt that leaves the original
// archive intact must also preserve its stop flags and pending observations.
func (r *PathResolver) BeginReplacement() func(changed bool) {
	previous := r.replacement.Load()
	r.replacement.Store(previous + 1)
	return func(changed bool) {
		if changed {
			r.replacement.Store(previous + 2)
		} else {
			r.replacement.Store(previous)
		}
	}
}

// ArchiveGeneration identifies the save shown to a panel client.
func (r *PathResolver) ArchiveGeneration() uint64 {
	return r.replacement.Load()
}

// Never replay a queued edit against a different save after restoration.
func (r *PathResolver) LockEdit() error {
	return r.LockGeneration(r.ArchiveGeneration())
}

// LockGeneration checks the snapshot captured by the caller before doing any work.
func (r *PathResolver) LockGeneration(version uint64) error {
	if version%2 != 0 {
		return errors.New("正在替换存档，请稍后刷新重试")
	}
	r.ArchiveMu.Lock()
	if version != r.replacement.Load() {
		r.ArchiveMu.Unlock()
		return errors.New("存档已变更，请刷新后重试")
	}
	return nil
}

func NewPathResolver(dstConfig dstConfig.Config) (*PathResolver, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		// systemd services can run without HOME set; keep the resolver usable so
		// configured persistent_storage_root paths still work.
		home = "/root"
	}

	r := &PathResolver{
		homePath:  home,
		dstConfig: dstConfig,
	}
	// An old confirmation must not match the first archive after a panel
	// restart. Keep the generation even and within JavaScript's safe integers.
	r.replacement.Store(uint64(time.Now().UnixMilli()) * 2)
	return r, nil
}

// CheckCluster verifies the request's cluster after waiting for ArchiveMu.
func (r *PathResolver) CheckCluster(cluster string) error {
	cfg, err := r.dstConfig.GetDstConfig(cluster)
	if err != nil {
		return err
	}
	if cfg.Cluster != cluster {
		return errors.New("集群已变更，请刷新后重试")
	}
	return nil
}

func (r *PathResolver) KleiBasePath(clusterName string) string {
	config, err := r.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		log.Panic(err)
	}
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
			r.homePath,
			"Documents",
			"klei",
			"DoNotStarveTogether",
		)
	}

	return filepath.Join(
		r.homePath,
		".klei",
		"DoNotStarveTogether",
	)
}

func (r *PathResolver) ClusterPath(cluster string) string {
	return filepath.Join(
		r.KleiBasePath(cluster),
		cluster,
	)
}

func (r *PathResolver) LevelPath(cluster, level string) string {
	return filepath.Join(
		r.ClusterPath(cluster),
		level,
	)
}

func (r *PathResolver) DataFilePath(
	cluster,
	level,
	fileName string,
) string {

	return filepath.Join(
		r.LevelPath(cluster, level),
		fileName,
	)
}

func (r *PathResolver) ClusterIniPath(clusterName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, "cluster.ini")
}

func (r *PathResolver) ClusterTokenPath(clusterName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, "cluster_token.txt")
}

func (r *PathResolver) AdminlistPath(clusterName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, "adminlist.txt")
}

func (r *PathResolver) BlocklistPath(clusterName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, "blocklist.txt")
}
func (r *PathResolver) BlacklistPath(clusterName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, "blocklist.txt")
}

func (r *PathResolver) WhitelistPath(clusterName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, "whitelist.txt")
}

func (r *PathResolver) ModoverridesPath(clusterName, levelName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, levelName, "modoverrides.lua")
}

func (r *PathResolver) LeveldataoverridePath(clusterName, levelName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, levelName, "leveldataoverride.lua")
}

func (r *PathResolver) ServerIniPath(clusterName string, levelName string) string {
	return filepath.Join(r.KleiBasePath(clusterName), clusterName, levelName, "server.ini")
}

func (r *PathResolver) ServerLogPath(cluster string, levelName string) string {
	return filepath.Join(r.LevelPath(cluster, levelName), "server_log.txt")
}

// UgcWorkshopRoot 是 ACF 清单和 content 目录的共同根目录。
func (r *PathResolver) UgcWorkshopRoot(clusterName, levelName string) (string, error) {
	config, err := r.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(levelName) == "" || !filepath.IsLocal(levelName) || filepath.Base(levelName) != levelName || levelName == "." {
		return "", errors.New("无效的世界目录")
	}
	if config.Ugc_directory != "" {
		return config.Ugc_directory, nil
	}
	if config.Force_install_dir == "" || !filepath.IsLocal(clusterName) || filepath.Base(clusterName) != clusterName || clusterName == "." {
		return "", errors.New("未配置有效的游戏目录或集群")
	}
	return filepath.Join(config.InstallDir(), "ugc_mods", clusterName, levelName), nil
}

func (r *PathResolver) GetUgcModPath(clusterName string) string {
	config, _ := r.dstConfig.GetDstConfig(clusterName)
	if config.Ugc_directory != "" {
		return config.Ugc_directory
	}
	return filepath.Join(config.InstallDir(), "ugc_mods")
}

func (r *PathResolver) GetModSetup(clusterName string) string {
	cluster, _ := r.dstConfig.GetDstConfig(clusterName)
	dstServerPath := cluster.Force_install_dir
	if r.IsBeta(clusterName) {
		dstServerPath = dstServerPath + "-beta"
	}
	return filepath.Join(dstServerPath, "mods", "dedicated_server_mods_setup.lua")
}

func (r *PathResolver) IsBeta(clusterName string) bool {
	config, err := r.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return false
	}
	return config.Beta == 1
}

func (r *PathResolver) GetLocalDstVersion(clusterName string) (int64, error) {
	dstConfig, err := r.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return 0, err
	}
	dstInstallDir := dstConfig.Force_install_dir
	if dstConfig.Beta == 1 {
		dstInstallDir = dstInstallDir + "-beta"
	}
	versionTextPath := filepath.Join(dstInstallDir, "version.txt")
	return r.dstVersion(versionTextPath)
}

func (r *PathResolver) GetLastDstVersion() (int64, error) {
	url := config.Cfg.DstVersionUrl
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		log.Println(err)
		return -1, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Println(err)
		return -1, err
	}
	s := string(body)
	veriosn, err := strconv.Atoi(s)
	if err != nil {
		veriosn = 0
	}
	return int64(veriosn), nil
}

func (r *PathResolver) dstVersion(versionTextPath string) (int64, error) {
	// 使用filepath.Clean确保路径格式正确
	cleanPath := filepath.Clean(versionTextPath)

	// 使用filepath.Abs获取绝对路径
	absPath, err := filepath.Abs(cleanPath)
	if err != nil {
		log.Println("Error getting absolute path:", err)
		return 0, err
	}
	// 打印绝对路径
	log.Println("Absolute Path:", absPath)

	version, err := fileUtils.ReadFile(versionTextPath)
	if err != nil {
		log.Println(err)
		return 0, err
	}
	version = strings.Replace(version, "\r", "", -1)
	version = strings.Replace(version, "\n", "", -1)
	l, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		log.Println(err)
		return 0, err
	}
	return l, nil
}
