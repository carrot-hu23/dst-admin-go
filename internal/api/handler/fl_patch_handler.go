package handler

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/flpatch"
	"github.com/gin-gonic/gin"
)

type FlPatchHandler struct {
	service *flpatch.Service
	archive *archive.PathResolver
}

func NewFlPatchHandler(service *flpatch.Service, resolver *archive.PathResolver) *FlPatchHandler {
	return &FlPatchHandler{service: service, archive: resolver}
}
func (h *FlPatchHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/fl-patch", h.Status)
	router.PUT("/api/fl-patch/enabled", h.SetEnabled)
	router.PUT("/api/fl-patch/config", h.SaveConfig)
	router.POST("/api/fl-patch/install", h.Install)
}
func patchReply(c *gin.Context, data interface{}, err error) {
	if err != nil {
		c.JSON(http.StatusBadRequest, response.Response{Code: 400, Msg: err.Error()})
		return
	}
	c.JSON(http.StatusOK, response.Response{Code: 200, Msg: "success", Data: data})
}
func (h *FlPatchHandler) Status(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	data, err := h.service.Get(context.GetClusterName(c))
	patchReply(c, data, err)
}
func (h *FlPatchHandler) SetEnabled(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Enabled == nil {
		patchReply(c, nil, fmt.Errorf("enabled 必须是布尔值"))
		return
	}
	// SetEnabled reads and rewrites the whole dst_config, including archive paths.
	if err := h.archive.LockEdit(); err != nil {
		patchReply(c, nil, err)
		return
	}
	defer h.archive.ArchiveMu.Unlock()
	patchReply(c, nil, h.service.SetEnabled(context.GetClusterName(c), *body.Enabled))
}
func (h *FlPatchHandler) SaveConfig(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	var body struct {
		Config    *string `json:"config"`
		CPUConfig *string `json:"cpu_config"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Config == nil {
		patchReply(c, nil, fmt.Errorf("config 必须是文本"))
		return
	}
	patchReply(c, nil, h.service.SaveConfig(context.GetClusterName(c), *body.Config, body.CPUConfig))
}
func (h *FlPatchHandler) Install(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, flpatch.MaxUpload+(1<<20))
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		if c.Request.MultipartForm != nil {
			defer c.Request.MultipartForm.RemoveAll()
		}
		patchReply(c, nil, fmt.Errorf("无法读取上传文件，ZIP 包不能超过 64 MiB"))
		return
	}
	defer c.Request.MultipartForm.RemoveAll()
	files := c.Request.MultipartForm.File["file"]
	if len(files) != 1 || len(c.Request.MultipartForm.File) != 1 {
		patchReply(c, nil, fmt.Errorf("只允许上传一个 ZIP 文件"))
		return
	}
	file := files[0]
	if strings.Contains(file.Filename, "..") || strings.ContainsAny(file.Filename, "/\\:") || !strings.EqualFold(filepath.Ext(file.Filename), ".zip") {
		patchReply(c, nil, fmt.Errorf("只允许 ZIP 文件"))
		return
	}
	f, err := file.Open()
	if err != nil {
		patchReply(c, nil, err)
		return
	}
	defer f.Close()
	version, err := h.service.Install(context.GetClusterName(c), f, file.Size)
	patchReply(c, gin.H{"version": version}, err)
}
