package handler

import (
	"net/http"

	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/moddownload"
	"github.com/gin-gonic/gin"
)

type ModDownloadHandler struct{ service *moddownload.Service }

func NewModDownloadHandler(service *moddownload.Service) *ModDownloadHandler {
	return &ModDownloadHandler{service: service}
}

func (h *ModDownloadHandler) RegisterRoute(router *gin.RouterGroup) {
	router.POST("/api/game/mod-download/repair", h.Repair)
}

func (h *ModDownloadHandler) Repair(ctx *gin.Context) {
	if err := h.service.Repair(context.GetClusterName(ctx)); err != nil {
		ctx.JSON(http.StatusOK, response.Response{Code: 500, Msg: err.Error()})
		return
	}
	ctx.JSON(http.StatusOK, response.Response{Code: 200, Msg: "success"})
}
