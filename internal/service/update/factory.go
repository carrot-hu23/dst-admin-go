package update

import (
	"dst-admin-go/internal/pkg/utils"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/moddownload"
	"sync"
)

type Service struct {
	mu       sync.Mutex
	config   dstConfig.Config
	platform Update
}

func NewUpdateService(config dstConfig.Config, repair *moddownload.Service) *Service {
	var platform Update
	if utils.IsWindow() {
		platform = NewWindowUpdate(config)
	} else {
		platform = NewLinuxUpdate(config, repair)
	}
	return &Service{config: config, platform: platform}
}

func (s *Service) Update(cluster string) error { return s.UpdateWithCleanup(cluster, false) }

func (s *Service) UpdateWithCleanup(cluster string, clean bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if clean {
		cfg, err := s.config.GetDstConfig(cluster)
		if err != nil {
			return err
		}
		if err = cleanupSteamDownloadCache(cfg); err != nil {
			return err
		}
	}
	return s.platform.Update(cluster)
}
