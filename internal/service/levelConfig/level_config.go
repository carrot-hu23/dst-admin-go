package levelConfig

import (
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

type Item struct {
	Name       string `json:"name"`
	File       string `json:"file"`
	RunVersion int64  `json:"runVersion"`
	Version    int64  `json:"Version"`
}

type LevelConfig struct {
	LevelList []Item `json:"levelList"`
}

// LevelInfo 世界配置结构体
type LevelInfo struct {
	IsMaster          bool      `json:"isMaster"`
	LevelName         string    `json:"levelName"`
	Uuid              string    `json:"uuid"`
	RunVersion        int64     `json:"runVersion"`
	Leveldataoverride string    `json:"leveldataoverride"`
	Modoverrides      string    `json:"modoverrides"`
	ServerIni         ServerIni `json:"server_ini"`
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

func NewMasterServerIni() ServerIni {
	return ServerIni{
		ServerPort:     10999,
		IsMaster:       true,
		Name:           "Master",
		Id:             10000,
		EncodeUserPath: true,
	}
}

func NewCavesServerIni() ServerIni {
	return ServerIni{
		ServerPort:         10998,
		IsMaster:           false,
		Name:               "Caves",
		Id:                 10010,
		EncodeUserPath:     true,
		AuthenticationPort: 8766,
		MasterServerPort:   27016,
	}
}

type LevelConfigUtils struct {
	archive *archive.PathResolver
}

func NewLevelConfigUtils(archive *archive.PathResolver) *LevelConfigUtils {
	return &LevelConfigUtils{
		archive: archive,
	}
}

func WriteLevel(dir string, level *LevelInfo) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	var batch fileUtils.Batch
	defer batch.Cleanup()
	if err := stageLevel(&batch, dir, level, true); err != nil {
		return err
	}
	return batch.Commit()
}

func StageLevel(batch *fileUtils.Batch, dir string, level *LevelInfo) error {
	return stageLevel(batch, dir, level, false)
}

func stageLevel(batch *fileUtils.Batch, dir string, level *LevelInfo, create bool) error {
	server, err := serverIniBytes(dir, level.ServerIni, create)
	if err != nil {
		return fmt.Errorf("%s/server.ini: %w", level.Uuid, err)
	}
	for _, file := range []struct{ name, content string }{
		{"leveldataoverride.lua", level.Leveldataoverride},
		{"modoverrides.lua", level.Modoverrides},
		{"server.ini", string(server)},
	} {
		if err = batch.Stage(filepath.Join(dir, file.name), []byte(file.content)); err != nil {
			return fmt.Errorf("%s/%s: %w", level.Uuid, file.name, err)
		}
	}
	return nil
}

func (p *LevelConfigUtils) GetLevelConfig(clusterName string) (*LevelConfig, error) {
	clusterBasePath := p.archive.ClusterPath(clusterName)
	jsonPath := filepath.Join(clusterBasePath, "level.json")
	if err := os.MkdirAll(clusterBasePath, 0755); err != nil {
		return nil, err
	}
	if !fileUtils.Exists(jsonPath) {
		if err := fileUtils.WriteAtomic(jsonPath, []byte("{}")); err != nil {
			return nil, err
		}
	}
	// 打开JSON文件
	file, err := os.Open(jsonPath)
	if err != nil {
		log.Println("无法打开level.json文件:", err)
		return nil, err
	}
	defer file.Close()

	// 解码JSON数据
	var config LevelConfig
	decoder := json.NewDecoder(file)
	err = decoder.Decode(&config)
	if err != nil {
		log.Println("无法解析level.json文件:", err)
		return nil, err
	}

	if len(config.LevelList) == 0 {
		masterLevelPath := filepath.Join(clusterBasePath, "Master")
		if !fileUtils.Exists(masterLevelPath) {
			master := LevelInfo{
				IsMaster:          true,
				LevelName:         "Forest",
				Uuid:              "Master",
				Leveldataoverride: "return {}",
				Modoverrides:      "return {}",
				ServerIni:         NewMasterServerIni(),
			}
			if err := WriteLevel(masterLevelPath, &master); err != nil {
				return nil, err
			}
			config.LevelList = append(config.LevelList, Item{
				Name: "Forest",
				File: "Master",
			})
			if err := p.SaveLevelConfig(clusterName, &config); err != nil {
				return nil, err
			}
		} else {
			config.LevelList = append(config.LevelList, Item{
				Name: "Forest",
				File: "Master",
			})
			cavesLevelPath := filepath.Join(clusterBasePath, "Caves")
			if fileUtils.Exists(cavesLevelPath) {
				config.LevelList = append(config.LevelList, Item{
					Name: "Caves",
					File: "Caves",
				})
			}
			if err := p.SaveLevelConfig(clusterName, &config); err != nil {
				return nil, err
			}
		}
	}

	return &config, nil
}

func (p *LevelConfigUtils) SaveLevelConfig(clusterName string, levelConfig *LevelConfig) error {
	clusterBasePath := p.archive.ClusterPath(clusterName)
	jsonPath := filepath.Join(clusterBasePath, "level.json")
	data, err := json.Marshal(levelConfig)
	if err != nil {
		return err
	}
	return fileUtils.WriteAtomic(jsonPath, data)
}
