package game

import (
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/flpatch"
	"dst-admin-go/internal/service/levelConfig"
	"dst-admin-go/internal/service/moddownload"
	"runtime"
)

func NewGame(dstConfig dstConfig.Config, levelConfigUtils *levelConfig.LevelConfigUtils, patch *flpatch.Service, repair *moddownload.Service) Process {
	if runtime.GOOS == "windows" {
		return NewWindowProcess(&dstConfig, levelConfigUtils)
	}
	return NewLinuxProcess(dstConfig, levelConfigUtils, patch, repair)
}
