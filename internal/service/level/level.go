package level

import (
	"dst-admin-go/internal/pkg/utils/dstUtils"
	"dst-admin-go/internal/pkg/utils/fileUtils"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/levelConfig"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type worldProcess interface {
	StopLocked(cluster, level string) error
	Status(cluster, level string) (bool, error)
}

// LevelService 关卡服务结构体
type LevelService struct {
	gameProcess      worldProcess
	dstConfig        dstConfig.Config
	resolver         *archive.PathResolver
	levelConfigUtils *levelConfig.LevelConfigUtils
}

// NewLevelService 创建关卡服务实例
func NewLevelService(gameProcess worldProcess, dstConfig dstConfig.Config, resolver *archive.PathResolver, levelConfigUtils *levelConfig.LevelConfigUtils) *LevelService {
	return &LevelService{
		gameProcess:      gameProcess,
		dstConfig:        dstConfig,
		resolver:         resolver,
		levelConfigUtils: levelConfigUtils,
	}
}

func (l *LevelService) ArchiveGeneration() uint64 {
	return l.resolver.ArchiveGeneration()
}

// LevelSnapshot reads the list and its archive generation under the same lock.
func (l *LevelService) LevelSnapshot(clusterName string, statusOnly bool) ([]levelConfig.LevelInfo, uint64, error) {
	l.resolver.ArchiveMu.Lock()
	defer l.resolver.ArchiveMu.Unlock()
	if err := l.resolver.CheckCluster(clusterName); err != nil {
		return nil, 0, err
	}
	config, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return nil, 0, err
	}
	levels := make([]levelConfig.LevelInfo, 0, len(config.LevelList))
	for _, item := range config.LevelList {
		world, err := l.getLevel(clusterName, item.File)
		if err != nil {
			if !statusOnly {
				return nil, 0, fmt.Errorf("%s: %w", item.File, err)
			}
			// Broken configuration must not hide the process or disable stopping it.
			world = levelConfig.LevelInfo{Uuid: item.File, IsMaster: item.File == "Master"}
		}
		world.LevelName = item.Name
		world.RunVersion = item.RunVersion
		levels = append(levels, world)
	}
	return levels, l.resolver.ArchiveGeneration(), nil
}

func (l *LevelService) getLevel(clusterName string, levelName string) (levelConfig.LevelInfo, error) {
	levelFolderPath := filepath.Join(l.resolver.ClusterPath(clusterName), levelName)
	// 读取 leveldataoverride.lua
	lPath := filepath.Join(levelFolderPath, "leveldataoverride.lua")
	leveldataoverride, err := fileUtils.ReadFile(lPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return levelConfig.LevelInfo{}, err
		}
		leveldataoverride = "return {}"
	}

	// 读取 modoverrides.lua
	mPath := filepath.Join(levelFolderPath, "modoverrides.lua")
	modoverrides, err := fileUtils.ReadFile(mPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return levelConfig.LevelInfo{}, err
		}
		modoverrides = "return {}"
	}

	// 读取 server.ini
	sPath := filepath.Join(levelFolderPath, "server.ini")
	serverIni, err := levelConfig.ReadServerIni(sPath, levelName == "Master")
	if err != nil {
		return levelConfig.LevelInfo{}, err
	}

	return levelConfig.LevelInfo{
		IsMaster:          levelName == "Master",
		LevelName:         levelName,
		Uuid:              levelName,
		Leveldataoverride: leveldataoverride,
		Modoverrides:      modoverrides,
		ServerIni:         serverIni,
	}, nil
}

func (l *LevelService) UpdateLevels(clusterName string, levels []levelConfig.LevelInfo, generation uint64) error {
	if err := l.resolver.LockGeneration(generation); err != nil {
		return err
	}
	defer l.resolver.ArchiveMu.Unlock()
	if err := l.resolver.CheckCluster(clusterName); err != nil {
		return err
	}
	config, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return err
	}
	indices := map[string]int{}
	for i, item := range config.LevelList {
		indices[item.File] = i
	}
	for _, world := range levels {
		if _, ok := indices[world.Uuid]; !ok || world.Uuid == "" {
			return fmt.Errorf("世界不存在: %s", world.Uuid)
		}
	}
	dst, err := l.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		return err
	}
	var batch fileUtils.Batch
	defer batch.Cleanup()
	var mods strings.Builder
	seen := map[string]bool{}
	for i := range levels {
		world := &levels[i]
		if seen[world.Uuid] {
			return fmt.Errorf("世界重复: %s", world.Uuid)
		}
		seen[world.Uuid] = true
		if err := levelConfig.StageLevel(&batch, l.resolver.LevelPath(clusterName, world.Uuid), world); err != nil {
			return err
		}
		mods.WriteString(world.Modoverrides)
		mods.WriteByte('\n')
		config.LevelList[indices[world.Uuid]].Name = world.LevelName
	}
	if len(dstUtils.WorkshopIds(mods.String())) > 0 {
		if err := dstUtils.StageModsSetup(&batch, dst, mods.String()); err != nil {
			return err
		}
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	if err = batch.Stage(filepath.Join(l.resolver.ClusterPath(clusterName), "level.json"), data); err != nil {
		return err
	}
	return batch.Commit()
}

func (l *LevelService) CreateLevel(clusterName string, world *levelConfig.LevelInfo, generation uint64) error {
	if err := l.resolver.LockGeneration(generation); err != nil {
		return err
	}
	defer l.resolver.ArchiveMu.Unlock()
	if err := l.resolver.CheckCluster(clusterName); err != nil {
		return err
	}
	config, err := l.levelConfigUtils.GetLevelConfig(clusterName)
	if err != nil {
		return err
	}
	if world.Uuid == "" {
		world.Uuid = l.generateUUID()
	}
	for _, item := range config.LevelList {
		if item.File == world.Uuid {
			return fmt.Errorf("世界已存在: %s", world.Uuid)
		}
	}
	dir := l.resolver.LevelPath(clusterName, world.Uuid)
	if err = os.Mkdir(dir, 0755); err != nil {
		return err
	}
	if err = levelConfig.WriteLevel(dir, world); err == nil {
		config.LevelList = append(config.LevelList, levelConfig.Item{Name: world.LevelName, File: world.Uuid})
		err = l.levelConfigUtils.SaveLevelConfig(clusterName, config)
	}
	if err != nil { // Only discard the new configuration files we just created.
		for _, name := range []string{"leveldataoverride.lua", "modoverrides.lua", "server.ini"} {
			os.Remove(filepath.Join(dir, name))
		}
		os.Remove(dir)
	}
	return err
}

func (l *LevelService) DeleteLevel(clusterName string, levelName string, generation uint64) error {
	if levelName == "" || levelName == "Master" {
		return errors.New("不能删除主世界或空目录")
	}
	// Keep the verified archive locked through stop, recheck and removal.
	if err := l.resolver.LockGeneration(generation); err != nil {
		return err
	}
	defer l.resolver.ArchiveMu.Unlock()
	if err := l.resolver.CheckCluster(clusterName); err != nil {
		return err
	}
	lookup := func() (*levelConfig.LevelConfig, int, os.FileInfo, error) {
		cfg, err := l.levelConfigUtils.GetLevelConfig(clusterName)
		if err != nil {
			return nil, 0, nil, err
		}
		for i, item := range cfg.LevelList {
			if item.File == levelName {
				info, err := os.Lstat(l.resolver.LevelPath(clusterName, levelName))
				if err != nil {
					return nil, 0, nil, err
				}
				if !info.IsDir() {
					return nil, 0, nil, errors.New("无效的世界目录")
				}
				return cfg, i, info, nil
			}
		}
		return nil, 0, nil, fmt.Errorf("世界不存在: %s", levelName)
	}
	_, _, before, err := lookup()
	if err != nil {
		return err
	}
	if err = l.gameProcess.StopLocked(clusterName, levelName); err != nil {
		return err
	}
	config, i, now, err := lookup()
	if err != nil {
		return err
	}
	if !os.SameFile(before, now) {
		return errors.New("世界目录已变更，请刷新后重试")
	}
	running, err := l.gameProcess.Status(clusterName, levelName)
	if err != nil {
		return err
	}
	if running {
		return errors.New("世界仍在运行，请稍后重试")
	}
	dir := l.resolver.LevelPath(clusterName, levelName)
	work, err := os.MkdirTemp(filepath.Dir(filepath.Dir(dir)), ".delete-world-*")
	if err != nil {
		return err
	}
	defer os.Remove(work)
	old := filepath.Join(work, "original")
	if err = os.Rename(dir, old); err != nil {
		return err
	}
	config.LevelList = append(config.LevelList[:i], config.LevelList[i+1:]...)
	if err = l.levelConfigUtils.SaveLevelConfig(clusterName, config); err != nil {
		if rollback := os.Rename(old, dir); rollback != nil {
			return fmt.Errorf("回滚失败，世界保留在 %s: %w", old, errors.Join(err, rollback))
		}
		return err
	}
	if err = os.RemoveAll(old); err != nil {
		log.Printf("世界已删除，清理临时目录失败: %v", err)
	}
	return nil
}

// generateUUID 生成 UUID
func (l *LevelService) generateUUID() string {
	// 简化实现，实际应该使用标准的 UUID 生成库
	return "level_" + strconv.FormatInt(time.Now().UnixNano(), 10)
}
