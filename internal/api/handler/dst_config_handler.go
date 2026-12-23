package handler

import (
	"dst-admin-go/internal/collect"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"net/http"
	"runtime"

	"github.com/gin-gonic/gin"
)

type DstConfigHandler struct {
	dstConfig           dstConfig.Config
	archive             *archive.PathResolver
	rescheduleSnapshots func()
}

func NewDstConfigHandler(dstConfig dstConfig.Config, archive *archive.PathResolver, rescheduleSnapshots func()) *DstConfigHandler {
	return &DstConfigHandler{
		dstConfig:           dstConfig,
		archive:             archive,
		rescheduleSnapshots: rescheduleSnapshots,
	}
}

func (h *DstConfigHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("api/dst/config", h.GetDstConfig)
	router.POST("api/dst/config", h.SaveDstConfig)
}

// GetDstConfig 获取房间 dst 配置 swagger 注释
// @Summary 获取房间 dst 配置
// @Description 获取房间 dst 配置
// @Tags dstConfig
// @Accept json
// @Produce json
// @Success 200 {object} response.Response{data=dstConfig.DstConfig}
// @Router /api/game/dst/config [get]
func (h *DstConfigHandler) GetDstConfig(ctx *gin.Context) {

	clusterName := context.GetClusterName(ctx)

	config, err := h.dstConfig.GetDstConfig(clusterName)
	if err != nil {
		ctx.JSON(http.StatusOK, response.Response{
			Code: 500,
			Msg:  "failed to get dst config: " + err.Error(),
			Data: nil,
		})
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "success",
		Data: config,
	})
}

// SaveDstConfig 保存房间 dst 配置 swagger 注释
// @Summary 保存房间 dst 配置
// @Description 保存房间 dst 配置
// @Tags dstConfig
// @Accept json
// @Produce json
// @Param config body dstConfig.DstConfig true "dst 配置"
// @Success 200 {object} response.Response
// @Router /api/game/dst/config [post]
func (h *DstConfigHandler) SaveDstConfig(ctx *gin.Context) {
	config := dstConfig.DstConfig{}
	if err := ctx.ShouldBindJSON(&config); err != nil {
		ctx.JSON(400, gin.H{"error": "Invalid request body"})
		return
	}
	if dstConfig.PerformancePatchEnabled(config.Bin) && (runtime.GOOS != "linux" || runtime.GOARCH != "amd64") {
		ctx.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: "性能补丁启动模式仅支持 Linux x86-64"})
		return
	}
	if err := h.archive.LockEdit(); err != nil {
		response.FailWithMessage(err.Error(), ctx)
		return
	}
	defer h.archive.ArchiveMu.Unlock()
	cluster := context.GetClusterName(ctx)
	current, err := h.dstConfig.GetDstConfig(cluster)
	if err != nil {
		response.FailWithMessage(err.Error(), ctx)
		return
	}
	if original := context.GetDstConfig(ctx); original != nil && *original != current {
		response.FailWithMessage("服务器配置已变更，请刷新后重试", ctx)
		return
	}
	if config.Cluster == "" {
		config.Cluster = current.Cluster
	}
	switched := config.Cluster != current.Cluster || config.Persistent_storage_root != current.Persistent_storage_root || config.Conf_dir != current.Conf_dir
	committed := false
	if switched {
		// Invalidate queued edits that would otherwise resolve against a new archive.
		finish := h.archive.BeginReplacement()
		defer func() { finish(committed) }()
	}
	err = h.dstConfig.SaveDstConfig(cluster, config)
	if err != nil {
		ctx.JSON(http.StatusOK, response.Response{
			Code: 500,
			Msg:  "failed to save dst config: " + err.Error(),
			Data: nil,
		})
		return
	}
	committed = true
	if switched || config.Backup != "" && config.Backup != current.Backup {
		h.rescheduleSnapshots()
	}
	clusterPath := h.archive.ClusterPath(config.Cluster)
	if collect.Collector != nil {
		collect.Collector.ReCollect(clusterPath, config.Cluster)
	}
	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "DstConfig saved successfully",
		Data: nil,
	})
}
