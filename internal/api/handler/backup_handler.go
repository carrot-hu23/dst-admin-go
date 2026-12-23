package handler

import (
	"errors"
	"io"
	"net/http"
	"os"

	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/backup"

	"github.com/gin-gonic/gin"
)

type BackupHandler struct {
	backupService *backup.BackupService
}

func NewBackupHandler(backupService *backup.BackupService) *BackupHandler {
	return &BackupHandler{
		backupService: backupService,
	}
}

func (h *BackupHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/game/backup", h.GetBackupList)
	router.POST("/api/game/backup", h.CreateBackup)
	router.DELETE("/api/game/backup", h.DeleteBackup)
	router.PUT("/api/game/backup", h.RenameBackup)
	router.GET("/api/game/backup/download", h.DownloadBackup)
	router.POST("/api/game/backup/upload", h.UploadBackup)
	router.GET("/api/game/backup/restore", h.RestoreBackup)
	router.GET("/backup/restore", h.RestoreBackup)
	router.POST("/api/game/backup/snapshot/setting", h.SaveBackupSnapshotsSetting)
	router.GET("/api/game/backup/snapshot/setting", h.GetBackupSnapshotsSetting)
	router.GET("/api/game/backup/snapshot/list", h.BackupSnapshotsList)
}

func backupFailure(ctx *gin.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, backup.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, backup.ErrConflict), errors.Is(err, os.ErrExist):
		status = http.StatusConflict
	case errors.Is(err, os.ErrNotExist):
		status = http.StatusNotFound
	}
	ctx.AbortWithStatusJSON(status, response.Response{Code: status, Msg: err.Error()})
}

func backupResult(ctx *gin.Context, err error, msg string) {
	if err != nil {
		backupFailure(ctx, err)
		return
	}
	response.OkWithMessage(msg, ctx)
}

// DeleteBackup 删除备份
// @Summary 删除备份
// @Description 删除指定的备份文件
// @Tags backup
// @Accept json
// @Produce json
// @Param fileNames body []string true "要删除的文件名列表"
// @Success 200 {object} response.Response
// @Router /api/game/backup [delete]
func (h *BackupHandler) DeleteBackup(ctx *gin.Context) {
	var body struct {
		FileNames []string `json:"fileNames"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		backupFailure(ctx, backup.ErrInvalid)
		return
	}
	backupResult(ctx, h.backupService.DeleteBackup(context.GetClusterName(ctx), body.FileNames), "delete backups success")
}

// DownloadBackup 下载备份
// @Summary 下载备份
// @Description 下载指定的备份文件
// @Tags backup
// @Accept json
// @Produce json
// @Param fileName query string true "备份文件名"
// @Success 200 {object} response.Response
// @Router /api/game/backup/download [get]
func (h *BackupHandler) DownloadBackup(ctx *gin.Context) {
	if err := h.backupService.DownloadBackup(ctx, context.GetClusterName(ctx), ctx.Query("fileName")); err != nil {
		backupFailure(ctx, err)
	}
}

// GetBackupList 获取备份列表
// @Summary 获取备份列表
// @Description 获取当前集群的所有备份文件列表
// @Tags backup
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup [get]
func (h *BackupHandler) GetBackupList(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	list, err := h.backupService.GetBackupList(context.GetClusterName(ctx))
	if err != nil {
		backupFailure(ctx, err)
		return
	}
	response.OkWithData(list, ctx)
}

// RenameBackup 重命名备份
// @Summary 重命名备份
// @Description 重命名指定的备份文件
// @Tags backup
// @Accept json
// @Produce json
// @Param request body object true "请求体" schema-example({"fileName": "old_name", "newName": "new_name"})
// @Success 200 {object} response.Response
// @Router /api/game/backup [put]
func (h *BackupHandler) RenameBackup(ctx *gin.Context) {

	var body struct {
		FileName string `json:"fileName"`
		NewName  string `json:"newName"`
	}
	if err := ctx.ShouldBindJSON(&body); err != nil {
		backupFailure(ctx, backup.ErrInvalid)
		return
	}
	backupResult(ctx, h.backupService.RenameBackup(context.GetClusterName(ctx), body.FileName, body.NewName), "rename backup success")
}

// RestoreBackup 恢复备份
// @Summary 恢复备份
// @Description 从备份文件恢复游戏存档
// @Tags backup
// @Accept json
// @Produce json
// @Param backupName query string true "备份文件名"
// @Success 200 {object} response.Response
// @Router /api/game/backup/restore [get]
func (h *BackupHandler) RestoreBackup(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	backupResult(ctx, h.backupService.RestoreBackup(context.GetClusterName(ctx), ctx.Query("backupName")), "restore backup success")
}

// UploadBackup 上传备份
// @Summary 上传备份
// @Description 上传新的备份文件
// @Tags backup
// @Accept multipart/form-data
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup/upload [post]
func (h *BackupHandler) UploadBackup(ctx *gin.Context) {

	form, err := ctx.MultipartForm()
	if err != nil {
		backupFailure(ctx, backup.ErrInvalid)
		return
	}
	backupResult(ctx, h.backupService.UploadBackup(context.GetClusterName(ctx), form.File["file"]), "upload backup success")
}

// CreateBackup 创建备份
// @Summary 创建备份
// @Description 创建新的游戏存档备份
// @Tags backup
// @Accept json
// @Produce json
// @Param backupName query string false "备份名称"
// @Success 200 {object} response.Response
// @Router /api/game/backup [post]
func (h *BackupHandler) CreateBackup(ctx *gin.Context) {
	var body struct {
		BackupName string `json:"backupName" form:"backupName"`
	}
	if err := ctx.ShouldBind(&body); err != nil && !errors.Is(err, io.EOF) {
		backupFailure(ctx, backup.ErrInvalid)
		return
	}
	if body.BackupName == "" {
		body.BackupName = ctx.Query("backupName")
	}
	backupResult(ctx, h.backupService.CreateBackup(context.GetClusterName(ctx), body.BackupName), "create backup success")
}

// SaveBackupSnapshotsSetting 保存快照设置
// @Summary 保存快照设置
// @Description 保存自动快照备份的设置
// @Tags backup
// @Accept json
// @Produce json
// @Param setting body model.BackupSnapshot true "快照设置"
// @Success 200 {object} response.Response
// @Router /api/game/backup/snapshot/setting [post]
func (h *BackupHandler) SaveBackupSnapshotsSetting(ctx *gin.Context) {

	var input model.BackupSnapshot
	if err := ctx.ShouldBind(&input); err != nil {
		backupFailure(ctx, backup.ErrInvalid)
		return
	}
	saved, err := h.backupService.SaveSnapshotSettings(context.GetClusterName(ctx), input)
	if err != nil {
		backupFailure(ctx, err)
		return
	}
	response.OkWithData(saved, ctx)
}

// GetBackupSnapshotsSetting 获取快照设置
// @Summary 获取快照设置
// @Description 获取自动快照备份的设置
// @Tags backup
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup/snapshot/setting [get]
func (h *BackupHandler) GetBackupSnapshotsSetting(ctx *gin.Context) {

	ctx.Header("Cache-Control", "no-store")
	settings, err := h.backupService.SnapshotSettings(context.GetClusterName(ctx))
	if err != nil {
		backupFailure(ctx, err)
		return
	}
	response.OkWithData(settings, ctx)
}

// BackupSnapshotsList 获取快照列表
// @Summary 获取快照列表
// @Description 获取当前集群的所有快照备份列表
// @Tags backup
// @Accept json
// @Produce json
// @Success 200 {object} response.Response
// @Router /api/game/backup/snapshot/list [get]
func (h *BackupHandler) BackupSnapshotsList(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	clusterName := context.GetClusterName(ctx)

	list, err := h.backupService.GetBackupList(clusterName)
	if err != nil {
		backupFailure(ctx, err)
		return
	}
	snapshots := []backup.BackupInfo{}
	for _, item := range list {
		if backup.IsSnapshot(item.FileName, clusterName) {
			snapshots = append(snapshots, item)
		}
	}
	response.OkWithData(snapshots, ctx)
}
