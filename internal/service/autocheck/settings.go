package autocheck

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/levelConfig"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	gameUpdate = "UPDATE_GAME"
	levelDown  = "LEVEL_DOWN"
	levelMod   = "LEVEL_MOD"
)

var safeName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type key struct{ kind, uuid string }

func validName(name string) bool {
	return safeName.MatchString(name) && !strings.Contains(name, "..")
}

// GetLevelConfig may create a default world. Checking settings must be read-only.
func (s *Service) levels(cluster string) ([]levelConfig.Item, error) {
	if !validName(cluster) {
		return nil, errors.New("无效的集群目录")
	}
	root := s.paths.ClusterPath(cluster)
	var config levelConfig.LevelConfig
	data, err := os.ReadFile(filepath.Join(root, "level.json"))
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if len(config.LevelList) == 0 {
		config.LevelList = []levelConfig.Item{{File: "Master", Name: "Forest"}, {File: "Caves", Name: "Caves"}}
	}
	levels := make([]levelConfig.Item, 0, len(config.LevelList))
	seen := make(map[string]bool)
	for _, level := range config.LevelList {
		if !validName(level.File) || seen[level.File] {
			continue
		}
		info, err := os.Stat(filepath.Join(root, level.File, "server.ini"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		seen[level.File] = true
		levels = append(levels, level)
	}
	return levels, nil
}

func (s *Service) List(cluster, kind string) ([]model.AutoCheck, error) {
	if !validName(cluster) || (kind != "" && kind != gameUpdate && kind != levelDown && kind != levelMod) {
		return nil, errors.New("无效的集群或检查类型")
	}
	var rows []model.AutoCheck
	db := s.db.Where("cluster_name = ?", cluster)
	if kind != "" {
		db = db.Where("check_type = ?", kind)
	}
	if err := db.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	// Old panels could insert duplicates. Use only the newest row for each target.
	saved := make(map[key]model.AutoCheck)
	for _, row := range rows {
		saved[key{row.CheckType, row.Uuid}] = row
	}
	result := make([]model.AutoCheck, 0)
	add := func(checkType, uuid, name string) {
		if kind != "" && kind != checkType {
			return
		}
		row, ok := saved[key{checkType, uuid}]
		if !ok {
			row = model.AutoCheck{ClusterName: cluster, CheckType: checkType, Uuid: uuid, Interval: 5, Times: 1, Sleep: 5}
		}
		row.LevelName = name
		result = append(result, row)
	}
	add(gameUpdate, gameUpdate+"_"+cluster, "")
	if kind != gameUpdate {
		levels, err := s.levels(cluster)
		if err != nil {
			return nil, err
		}
		for _, level := range levels {
			add(levelDown, level.File, level.Name)
			add(levelMod, level.File, level.Name)
		}
	}
	return result, nil
}

func validate(row model.AutoCheck) error {
	if row.Enable != 0 && row.Enable != 1 {
		return errors.New("开关值无效")
	}
	if row.Interval < 1 || row.Interval > 1440 {
		return errors.New("检测间隔应为 1 到 1440 分钟")
	}
	if row.CheckType != levelDown {
		if row.Times < 1 || row.Times > 30 || row.Sleep < 1 || row.Sleep > 3600 {
			return errors.New("公告次数应为 1 到 30 次，延迟应为 1 到 3600 秒")
		}
		if utf8.RuneCountInString(row.Announcement) > 1000 || strings.ContainsRune(row.Announcement, 0) {
			return errors.New("公告内容无效或超过 1000 字")
		}
	}
	return nil
}

func (s *Service) Save(cluster string, input model.AutoCheck) (*model.AutoCheck, error) {
	if input.CheckType == "" || (input.ClusterName != "" && input.ClusterName != cluster) {
		return nil, errors.New("集群或检查类型不匹配，请刷新后重试")
	}
	if input.CheckType == gameUpdate && input.Uuid == "" {
		input.Uuid = gameUpdate + "_" + cluster
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if err := s.paths.LockEdit(); err != nil {
		return nil, err
	}
	defer s.paths.ArchiveMu.Unlock()
	if err := s.paths.CheckCluster(cluster); err != nil {
		return nil, err
	}
	rows, err := s.List(cluster, input.CheckType)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Uuid != input.Uuid {
			continue
		}
		wasDisabled := row.Enable == 0
		row.Enable, row.Interval = input.Enable, input.Interval
		if row.CheckType != levelDown {
			row.Announcement, row.Times, row.Sleep = input.Announcement, input.Times, input.Sleep
		}
		if err := validate(row); err != nil {
			return nil, err
		}
		// An interrupted disable may have saved the switch but not cleared
		// the journal. A later enable must never replay such jobs.
		if wasDisabled && row.Enable == 1 && row.ID != 0 && row.CheckType != levelDown {
			if err := s.clearRuleLocked(cluster, row.ID); err != nil {
				return nil, err
			}
		}
		// ID, cluster, type and target come exclusively from the server-side list.
		if err := s.db.Save(&row).Error; err != nil {
			return nil, err
		}
		var cleanupErr error
		if row.Enable == 0 && row.CheckType != levelDown {
			cleanupErr = s.clearRuleLocked(cluster, row.ID)
		}
		select {
		case s.changed <- struct{}{}:
		default:
		}
		return &row, cleanupErr
	}
	return nil, errors.New("检查目标不存在，请刷新后重试")
}
