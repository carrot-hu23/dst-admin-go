package update

import (
	"dst-admin-go/internal/pkg/utils"
	"dst-admin-go/internal/service/dstConfig"
	"dst-admin-go/internal/service/moddownload"
)

func NewUpdateService(dstConfig dstConfig.Config, repair *moddownload.Service) Update {
	isWindow := utils.IsWindow()
	if isWindow {
		return NewWindowUpdate(dstConfig)
	}
	return NewLinuxUpdate(dstConfig, repair)
}
