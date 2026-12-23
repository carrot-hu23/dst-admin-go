package autocheck

import (
	"context"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/update"
	"log"
	"sync"
	"time"

	"gorm.io/gorm"
)

type Service struct {
	game.Process
	db                *gorm.DB
	updater           update.Update
	config            dstConfig.Config
	paths             *archive.PathResolver
	saveMu            sync.Mutex
	changed           chan struct{}
	stoppedGeneration uint64
	updates           sync.Mutex
	stopped           map[string]map[string]bool
}

func NewService(db *gorm.DB, process game.Process, updater update.Update, config dstConfig.Config, paths *archive.PathResolver) *Service {
	s := &Service{Process: process, db: db, updater: updater, config: config, paths: paths,
		changed: make(chan struct{}, 1), stopped: make(map[string]map[string]bool)}
	go s.watch()
	return s
}

type worker struct {
	generation uint64
	row        model.AutoCheck
	config     dstConfig.DstConfig
	cancel     context.CancelFunc
}

// Reconcile changes to the selected cluster, world list and rules, including edits
// made while a worker is waiting for its second check or sending announcements.
func (s *Service) watch() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	active := make(map[uint]worker)
	for {
		s.refresh(active)
		select {
		case <-s.changed:
		case <-ticker.C:
		}
	}
}

func (s *Service) refresh(active map[uint]worker) {
	defer func() {
		if r := recover(); r != nil {
			log.Println("自动检查加载异常", r)
		}
	}()
	generation := s.paths.ArchiveGeneration()
	if generation%2 != 0 {
		return
	}
	var count int64
	if err := s.db.Model(&model.AutoCheck{}).Where("enable = ?", 1).Count(&count).Error; err != nil {
		log.Println("读取自动检查失败", err)
		return
	}
	var cfg dstConfig.DstConfig
	var rows []model.AutoCheck
	if count > 0 {
		var err error
		cfg, err = s.config.GetDstConfig("")
		if err == nil {
			rows, err = s.List(cfg.Cluster, "")
		}
		if err != nil {
			log.Println("读取自动检查失败", err)
			return
		}
	}
	if generation != s.paths.ArchiveGeneration() {
		return
	}
	keep := make(map[uint]bool)
	for _, row := range rows {
		if row.Enable != 1 || validate(row) != nil {
			continue
		}
		keep[row.ID] = true
		if old, ok := active[row.ID]; ok {
			if old.generation == generation && old.row == row && old.config == cfg {
				continue
			}
			old.cancel()
		}
		ctx, cancel := context.WithCancel(context.Background())
		active[row.ID] = worker{generation, row, cfg, cancel}
		go s.run(ctx, row, cfg, generation)
	}
	for id, old := range active {
		if !keep[id] {
			old.cancel()
			delete(active, id)
		}
	}
}

func (s *Service) current(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, generation uint64) bool {
	if ctx.Err() != nil || generation != s.paths.ArchiveGeneration() {
		return false
	}
	now, err := s.config.GetDstConfig(row.ClusterName)
	if err != nil || now != cfg {
		return false
	}
	rows, err := s.List(row.ClusterName, row.CheckType)
	if err != nil {
		return false
	}
	for _, item := range rows {
		if item == row {
			return ctx.Err() == nil && generation == s.paths.ArchiveGeneration()
		}
	}
	return false
}

func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type observation struct {
	generation       uint64
	armed            bool
	verifyRecovery   bool
	recoveryAttempts int
	pending          string
	modWanted        string
	modAttempts      int
	retryAfter       time.Time
}

func (s *Service) run(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, generation uint64) {
	state := observation{generation: generation}
	interval := time.Duration(row.Interval) * time.Minute
	for ctx.Err() == nil {
		s.check(ctx, row, cfg, &state)
		if !wait(ctx, interval) {
			return
		}
	}
}

func (s *Service) check(ctx context.Context, row model.AutoCheck, cfg dstConfig.DstConfig, state *observation) {
	defer func() {
		if r := recover(); r != nil {
			state.pending = ""
			log.Println("自动检查异常", row.ClusterName, row.CheckType, row.Uuid, r)
		}
	}()
	if !s.current(ctx, row, cfg, state.generation) {
		state.pending = ""
		return
	}
	var err error
	if row.CheckType == levelDown {
		err = s.recoverWorld(ctx, row, cfg, state)
	} else {
		err = s.checkUpdate(ctx, row, cfg, state)
	}
	if err != nil && ctx.Err() == nil {
		state.pending = ""
		log.Println("自动检查失败", row.ClusterName, row.CheckType, row.Uuid, err)
	}
}
