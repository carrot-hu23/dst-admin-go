package gameConfig

import (
	"dst-admin-go/internal/pkg/utils/dstUtils"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/levelConfig"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-ini/ini"
)

const (
	ClusterIniTemplate      = "./static/template/cluster2.ini"
	MasterServerIniTemplate = "./static/template/master_server.ini"
	CavesServerIniTemplate  = "./static/template/caves_server.ini"
	ServerIniTemplate       = "./static/template/server.ini"
)

type ClusterIni struct {
	// [GAEMPLAY]
	GameMode        string `json:"game_mode"`
	MaxPlayers      uint   `json:"max_players"`
	Pvp             bool   `json:"pvp"`
	PauseWhenNobody bool   `json:"pause_when_nobody"`
	VoteEnabled     bool   `json:"vote_enabled"`
	VoteKickEnabled bool   `json:"vote_kick_enabled"`

	// [NETWORK]
	LanOnlyCluster     bool   `json:"lan_only_cluster"`
	ClusterIntention   string `json:"cluster_intention"`
	ClusterDescription string `json:"cluster_description"`
	ClusterPassword    string `json:"cluster_password"`
	ClusterName        string `json:"cluster_name"`
	OfflineCluster     bool   `json:"offline_cluster"`
	ClusterLanguage    string `json:"cluster_language"`
	WhitelistSlots     uint   `json:"whitelist_slots"`
	TickRate           uint   `json:"tick_rate"`

	// [MISC]
	ConsoleEnabled bool `json:"console_enabled"`
	MaxSnapshots   uint `json:"max_snapshots"`

	// [SHARD]
	ShardEnabled bool   `json:"shard_enabled"`
	BindIp       string `json:"bind_ip"`
	MasterIp     string `json:"master_ip"`
	MasterPort   uint   `json:"master_port"`
	ClusterKey   string `json:"cluster_key"`

	// [STEAM]
	SteamGroupId     string `json:"steam_group_id"`
	SteamGroupOnly   bool   `json:"steam_group_only"`
	SteamGroupAdmins bool   `json:"steam_group_admins"`
}
type ServerIni struct {

	// [NETWORK]
	ServerPort uint `json:"server_port"`
	// [SHARD]
	IsMaster bool   `json:"is_master"`
	Name     string `json:"name"`
	Id       uint   `json:"id"`

	// [ACCOUNT]
	EncodeUserPath bool `json:"encode_user_path"`

	// [STEAM]
	AuthenticationPort uint `json:"authentication_port"`
	MasterServerPort   uint `json:"master_server_port"`
}

type ClusterIniConfig struct {
	ArchiveGeneration uint64      `json:"archiveGeneration"`
	ClusterIni        *ClusterIni `json:"cluster"`
	Token             string      `json:"token"`
}
type GameConfig struct {
	archive          *archive.PathResolver
	levelConfigUtils *levelConfig.LevelConfigUtils
}

func NewGameConfig(archive *archive.PathResolver, levelConfigUtils *levelConfig.LevelConfigUtils) *GameConfig {
	return &GameConfig{
		archive:          archive,
		levelConfigUtils: levelConfigUtils,
	}
}

func (p *GameConfig) GetClusterIniConfig(clusterName string) (ClusterIniConfig, error) {
	p.archive.ArchiveMu.Lock()
	defer p.archive.ArchiveMu.Unlock()
	if err := p.archive.CheckCluster(clusterName); err != nil {
		return ClusterIniConfig{}, err
	}
	clusterIni, err := p.getClusterIniLocked(clusterName)
	if err != nil {
		return ClusterIniConfig{}, err
	}
	clusterToken, err := p.GetClusterToken(clusterName)
	if err != nil {
		return ClusterIniConfig{}, err
	}
	return ClusterIniConfig{
		ArchiveGeneration: p.archive.ArchiveGeneration(),
		ClusterIni:        &clusterIni,
		Token:             clusterToken,
	}, nil
}

func (p *GameConfig) SaveClusterIniConfig(clusterName string, config *ClusterIniConfig) error {
	if config == nil || config.ClusterIni == nil {
		return errors.New("缺少房间配置")
	}
	if err := p.archive.LockGeneration(config.ArchiveGeneration); err != nil {
		return err
	}
	defer p.archive.ArchiveMu.Unlock()
	if err := p.archive.CheckCluster(clusterName); err != nil {
		return err
	}
	var batch fileUtils.Batch
	defer batch.Cleanup()
	ini := dstUtils.ParseTemplate(ClusterIniTemplate, config.ClusterIni)
	if strings.TrimSpace(ini) == "" {
		return errors.New("房间配置模板无效")
	}
	if err := batch.Stage(p.archive.ClusterIniPath(clusterName), []byte(ini)); err != nil {
		return err
	}
	if err := batch.Stage(p.archive.ClusterTokenPath(clusterName), []byte(config.Token)); err != nil {
		return err
	}
	return batch.Commit()
}

func (p *GameConfig) GetClusterIni(clusterName string) (ClusterIni, error) {
	p.archive.ArchiveMu.Lock()
	defer p.archive.ArchiveMu.Unlock()
	return p.getClusterIniLocked(clusterName)
}

func (p *GameConfig) getClusterIniLocked(clusterName string) (ClusterIni, error) {
	clusterIniPath := p.archive.ClusterIniPath(clusterName)
	if err := fileUtils.CreateFileIfNotExists(clusterIniPath); err != nil {
		return ClusterIni{}, err
	}
	data, err := os.ReadFile(clusterIniPath)
	if err != nil {
		return ClusterIni{}, err
	}
	cfg, err := ini.Load(data)
	if err != nil {
		return ClusterIni{}, err
	}

	// [GAMEPLAY]
	GAMEPLAY := cfg.Section("GAMEPLAY")

	newClusterIni := ClusterIni{}

	newClusterIni.GameMode = GAMEPLAY.Key("game_mode").String()
	newClusterIni.MaxPlayers = GAMEPLAY.Key("max_players").MustUint(8)
	newClusterIni.Pvp = GAMEPLAY.Key("pvp").MustBool(false)
	newClusterIni.PauseWhenNobody = GAMEPLAY.Key("pause_when_empty").MustBool(true)
	newClusterIni.VoteEnabled = GAMEPLAY.Key("vote_enabled").MustBool(true)
	newClusterIni.VoteKickEnabled = GAMEPLAY.Key("vote_kick_enabled").MustBool(true)

	// [NETWORK]
	NETWORK := cfg.Section("NETWORK")

	newClusterIni.LanOnlyCluster = NETWORK.Key("lan_only_cluster").MustBool(false)
	newClusterIni.ClusterIntention = NETWORK.Key("cluster_intention").String()
	newClusterIni.ClusterPassword = NETWORK.Key("cluster_password").String()
	newClusterIni.ClusterDescription = NETWORK.Key("cluster_description").String()
	newClusterIni.ClusterName = NETWORK.Key("cluster_name").String()
	newClusterIni.OfflineCluster = NETWORK.Key("offline_cluster").MustBool(false)
	newClusterIni.ClusterLanguage = NETWORK.Key("cluster_language").MustString("zh")
	newClusterIni.WhitelistSlots = NETWORK.Key("whitelist_slots").MustUint(0)
	newClusterIni.TickRate = NETWORK.Key("tick_rate").MustUint(15)

	// [MISC]
	MISC := cfg.Section("MISC")

	newClusterIni.ConsoleEnabled = MISC.Key("console_enabled").MustBool(true)
	newClusterIni.MaxSnapshots = MISC.Key("max_snapshots").MustUint(6)

	// [SHARD]
	SHARD := cfg.Section("SHARD")

	newClusterIni.ShardEnabled = SHARD.Key("shard_enabled").MustBool(true)
	newClusterIni.BindIp = SHARD.Key("bind_ip").MustString("127.0.0.1")
	newClusterIni.MasterIp = SHARD.Key("master_ip").MustString("127.0.0.1")
	newClusterIni.MasterPort = SHARD.Key("master_port").MustUint(10888)
	newClusterIni.ClusterKey = SHARD.Key("cluster_key").String()

	// [STEAM]
	STEAM := cfg.Section("STEAM")

	newClusterIni.SteamGroupId = STEAM.Key("steam_group_id").MustString("")
	newClusterIni.SteamGroupOnly = STEAM.Key("steam_group_only").MustBool(false)
	newClusterIni.SteamGroupAdmins = STEAM.Key("steam_group_admins").MustBool(false)

	// Room text can contain literal inline comment characters and additional '='.
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "cluster_password":
			newClusterIni.ClusterPassword = strings.TrimSpace(value)
		case "cluster_description":
			newClusterIni.ClusterDescription = strings.TrimSpace(value)
		case "cluster_name":
			newClusterIni.ClusterName = strings.TrimSpace(value)
		case "cluster_key":
			newClusterIni.ClusterKey = strings.TrimSpace(value)
		}
	}
	return newClusterIni, nil
}

func (p *GameConfig) SaveClusterIni(clusterName string, clusterIni *ClusterIni) error {
	if err := p.archive.LockEdit(); err != nil {
		return err
	}
	defer p.archive.ArchiveMu.Unlock()
	clusterIniPath := p.archive.ClusterIniPath(clusterName)
	err := fileUtils.WriteAtomic(clusterIniPath, []byte(dstUtils.ParseTemplate(ClusterIniTemplate, clusterIni)))
	return err
}

func (p *GameConfig) GetClusterToken(clusterName string) (string, error) {
	data, err := os.ReadFile(p.archive.ClusterTokenPath(clusterName))
	if os.IsNotExist(err) {
		// A new room has no token until the first successful form submission.
		return "", nil
	}
	return string(data), err
}

func (p *GameConfig) SaveClusterToken(clusterName string, token string) error {
	if err := p.archive.LockEdit(); err != nil {
		return err
	}
	defer p.archive.ArchiveMu.Unlock()
	return fileUtils.WriteAtomic(p.archive.ClusterTokenPath(clusterName), []byte(token))
}

func readNames(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func (p *GameConfig) GetAdminList(cluster string) ([]string, error) {
	return readNames(p.archive.AdminlistPath(cluster))
}
func (p *GameConfig) GetBlackList(cluster string) ([]string, error) {
	return readNames(p.archive.BlacklistPath(cluster))
}
func (p *GameConfig) GetWhithList(cluster string) ([]string, error) {
	return readNames(p.archive.WhitelistPath(cluster))
}

var ErrListChanged = errors.New("名单已被其他操作修改，请刷新后重新编辑")

// The list editor replaces the full list. A ban from the player log only adds entries.
func (p *GameConfig) writeNames(path string, list []string, method string, original []string) error {
	if err := p.archive.LockEdit(); err != nil {
		return err
	}
	defer p.archive.ArchiveMu.Unlock()
	if list == nil || (method != "PUT" && len(list) == 0) {
		return errors.New("缺少名单数据")
	}
	current, err := readNames(path)
	if err != nil {
		return err
	}
	if method == "PUT" {
		if original == nil || !slices.Equal(current, original) {
			return ErrListChanged
		}
	} else {
		switch method {
		case "POST":
			list = append(current, list...)
		case "DELETE":
			remove := map[string]bool{}
			for _, name := range list {
				remove[strings.TrimSpace(name)] = true
			}
			list = nil
			for _, name := range current {
				if !remove[name] {
					list = append(list, name)
				}
			}
		default:
			return errors.New("不支持的名单操作")
		}
	}
	seen := map[string]bool{}
	var out strings.Builder
	for _, raw := range list {
		name := strings.TrimSpace(raw)
		if name == "" || strings.ContainsAny(name, "\r\n") {
			return errors.New("无效的玩家 ID")
		}
		if !seen[name] {
			seen[name] = true
			out.WriteString(name)
			out.WriteByte('\n')
		}
	}
	return fileUtils.WriteAtomic(path, []byte(out.String()))
}
func (p *GameConfig) SaveAdminList(cluster string, list []string, method string, original []string) error {
	return p.writeNames(p.archive.AdminlistPath(cluster), list, method, original)
}
func (p *GameConfig) SaveBlackList(cluster string, list []string, method string, original []string) error {
	return p.writeNames(p.archive.BlacklistPath(cluster), list, method, original)
}
func (p *GameConfig) SaveWhithList(cluster string, list []string, method string, original []string) error {
	return p.writeNames(p.archive.WhitelistPath(cluster), list, method, original)
}

type HomeConfigVO struct {
	ArchiveGeneration  uint64 `json:"archiveGeneration"`
	ClusterIntention   string `json:"clusterIntention"`
	ClusterName        string `json:"clusterName"`
	ClusterDescription string `json:"clusterDescription"`
	GameMode           string `json:"gameMode"`
	Pvp                bool   `json:"pvp"`
	MaxPlayers         uint   `json:"maxPlayers"`
	MaxSnapshots       uint   `json:"max_snapshots"`
	ClusterPassword    string `json:"clusterPassword"`
	Token              string `json:"token"`
	MasterMapData      string `json:"masterMapData"`
	CavesMapData       string `json:"cavesMapData"`
	ModData            string `json:"modData"`
	Otype              int64  `json:"type"`
	PauseWhenNobody    bool   `json:"pause_when_nobody"`
	VoteEnabled        bool   `json:"vote_enabled"`
}

func (p *GameConfig) GetHomeConfig(clusterName string) (HomeConfigVO, error) {
	p.archive.ArchiveMu.Lock()
	defer p.archive.ArchiveMu.Unlock()
	if err := p.archive.CheckCluster(clusterName); err != nil {
		return HomeConfigVO{}, err
	}
	clusterToken, err := p.GetClusterToken(clusterName)
	if err != nil {
		return HomeConfigVO{}, err
	}
	clusterIni, err := p.getClusterIniLocked(clusterName)
	if err != nil {
		return HomeConfigVO{}, err
	}
	masterData, err := fileUtils.ReadFile(p.archive.DataFilePath(clusterName, "Master", "leveldataoverride.lua"))
	if err != nil {
		return HomeConfigVO{}, err
	}
	cavesData, err := fileUtils.ReadFile(p.archive.DataFilePath(clusterName, "Caves", "leveldataoverride.lua"))
	if err != nil {
		return HomeConfigVO{}, err
	}
	modData, err := fileUtils.ReadFile(p.archive.DataFilePath(clusterName, "Master", "modoverrides.lua"))
	if err != nil {
		return HomeConfigVO{}, err
	}

	homeConfigVo := HomeConfigVO{
		ArchiveGeneration:  p.archive.ArchiveGeneration(),
		ClusterIntention:   clusterIni.ClusterIntention,
		ClusterName:        clusterIni.ClusterName,
		ClusterDescription: clusterIni.ClusterDescription,
		GameMode:           clusterIni.GameMode,
		Pvp:                clusterIni.Pvp,
		MaxPlayers:         clusterIni.MaxPlayers,
		MaxSnapshots:       clusterIni.MaxSnapshots,
		ClusterPassword:    clusterIni.ClusterPassword,
		Token:              clusterToken,
		PauseWhenNobody:    clusterIni.PauseWhenNobody,
		VoteEnabled:        clusterIni.VoteEnabled,
		MasterMapData:      masterData,
		CavesMapData:       cavesData,
		ModData:            modData,
	}
	return homeConfigVo, nil
}

func (p *GameConfig) SaveConfig(clusterName string, homeConfig HomeConfigVO) error {
	if err := p.archive.LockGeneration(homeConfig.ArchiveGeneration); err != nil {
		return err
	}
	defer p.archive.ArchiveMu.Unlock()
	if err := p.archive.CheckCluster(clusterName); err != nil {
		return err
	}
	modConfig := homeConfig.ModData
	if modConfig != "" {
		config, err := p.levelConfigUtils.GetLevelConfig(clusterName)
		if err != nil {
			return err
		}
		var batch fileUtils.Batch
		defer batch.Cleanup()
		for i := range config.LevelList {
			clusterPath := p.archive.ClusterPath(clusterName)
			if err := batch.Stage(filepath.Join(clusterPath, config.LevelList[i].File, "modoverrides.lua"), []byte(modConfig)); err != nil {
				return err
			}
		}
		var serverModSetup = ""
		workshopIds := dstUtils.WorkshopIds(modConfig)
		for _, workshopId := range workshopIds {
			serverModSetup += "ServerModSetup(\"" + workshopId + "\")\n"
		}
		if err := batch.Stage(p.archive.GetModSetup(clusterName), []byte(serverModSetup)); err != nil {
			return err
		}
		return batch.Commit()
	}
	return nil
}
