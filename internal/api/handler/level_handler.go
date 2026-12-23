package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/level"
	"dst-admin-go/internal/service/levelConfig"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

type LevelHandler struct {
	levelService *level.LevelService
}

func NewLevelHandler(levelService *level.LevelService) *LevelHandler {
	return &LevelHandler{
		levelService: levelService,
	}
}

func (h *LevelHandler) RegisterRoute(router *gin.RouterGroup) {
	level := router.Group("/api/cluster/level")
	{
		level.GET("", h.GetLevelList)
		level.POST("", h.CreateLevel)
		level.DELETE("", h.DeleteLevel)
		level.PUT("", h.UpdateLevels)
	}
}

// GetLevelList 获取世界列表
// @Summary 获取世界列表
// @Description 获取当前集群的所有世界(等级)列表
// @Tags level
// @Accept json
// @Produce json
// @Success 200 {object} response.Response{data=[]levelConfig.LevelInfo}
// @Router /api/cluster/level [get]
func (h *LevelHandler) GetLevelList(ctx *gin.Context) {
	clusterName := context.GetClusterName(ctx)
	ctx.Header("Cache-Control", "no-store")
	levels, generation, err := h.levelService.LevelSnapshot(clusterName, false)
	if err != nil {
		response.FailWithMessage(err.Error(), ctx)
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"code": 200, "msg": "get level list success", "data": levels, "archiveGeneration": generation,
	})
}

// Older non-browser clients (including NBot) create and remove worlds directly.
// Bind those operations to the generation at request entry. Editors must supply
// the generation from GET, never a freshly read generation for an old form.
func (h *LevelHandler) editGeneration(ctx *gin.Context) (uint64, bool) {
	raw, supplied := ctx.GetQuery("archiveGeneration")
	if !supplied && ctx.Request.Method != http.MethodPut && ctx.GetHeader("Origin") == "" && ctx.GetHeader("Sec-Fetch-Site") == "" {
		return h.levelService.ArchiveGeneration(), true
	}
	generation, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || generation == 0 || generation != h.levelService.ArchiveGeneration() {
		ctx.JSON(http.StatusOK, response.Response{Code: 409, Msg: "存档已变更，请刷新后重试"})
		return 0, false
	}
	return generation, true
}

// CreateLevel 创建世界
// @Summary 创建世界
// @Description 创建一个新的世界(等级)
// @Tags level
// @Accept json
// @Produce json
// @Param level body levelConfig.LevelInfo true "世界配置信息"
// @Success 200 {object} response.Response
// @Router /api/cluster/level [post]
func (h *LevelHandler) CreateLevel(ctx *gin.Context) {
	generation, ok := h.editGeneration(ctx)
	if !ok {
		return
	}
	clusterName := context.GetClusterName(ctx)

	var world levelConfig.LevelInfo
	if err := ctx.BindJSON(&world); err != nil {
		ctx.JSON(http.StatusOK, response.Response{
			Code: 400,
			Msg:  "invalid request",
			Data: nil,
		})
		return
	}

	if !validateLevelName(ctx, world.LevelName) || !validateUUID(ctx, world.Uuid) {
		return
	}
	err := h.levelService.CreateLevel(clusterName, &world, generation)
	if err != nil {
		ctx.JSON(http.StatusOK, response.Response{
			Code: 500,
			Msg:  "create level failed: " + err.Error(),
			Data: nil,
		})
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "create level success",
		Data: world,
	})
}

// DeleteLevel 删除世界
// @Summary 删除世界
// @Description 删除指定的世界
// @Tags level
// @Accept json
// @Produce json
// @Param levelName query string true "世界名称"
// @Success 200 {object} response.Response
// @Router /api/cluster/level [delete]
func (h *LevelHandler) DeleteLevel(ctx *gin.Context) {
	generation, ok := h.editGeneration(ctx)
	if !ok {
		return
	}
	clusterName := context.GetClusterName(ctx)
	levelName := ctx.Query("levelName")
	if !validateLevelName(ctx, levelName) {
		return
	}

	err := h.levelService.DeleteLevel(clusterName, levelName, generation)
	if err != nil {
		ctx.JSON(http.StatusOK, response.Response{
			Code: 500,
			Msg:  "delete level failed: " + err.Error(),
			Data: nil,
		})
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "delete level success",
		Data: nil,
	})
}

// UpdateLevels 批量更新世界
// @Summary 批量更新世界
// @Description 批量更新多个世界的配置信息
// @Tags level
// @Accept json
// @Produce json
// @Param levels body []levelConfig.LevelInfo true "世界配置信息列表"
// @Success 200 {object} response.Response
// @Router /api/cluster/level [put]
func (h *LevelHandler) UpdateLevels(ctx *gin.Context) {
	generation, ok := h.editGeneration(ctx)
	if !ok {
		return
	}
	clusterName := context.GetClusterName(ctx)
	// A panel status row is not an editable world. Pointers distinguish
	// missing files from files deliberately submitted as empty strings.
	var payload struct {
		Levels []struct {
			Uuid              string  `json:"uuid"`
			LevelName         *string `json:"levelName"`
			Leveldataoverride *string `json:"leveldataoverride"`
			Modoverrides      *string `json:"modoverrides"`
			ServerIni         struct {
				ServerPort         *uint   `json:"server_port"`
				IsMaster           *bool   `json:"is_master"`
				Name               *string `json:"name"`
				Id                 *uint   `json:"id"`
				EncodeUserPath     *bool   `json:"encode_user_path"`
				AuthenticationPort *uint   `json:"authentication_port"`
				MasterServerPort   *uint   `json:"master_server_port"`
			} `json:"server_ini"`
		} `json:"levels"`
	}
	if err := ctx.ShouldBindJSON(&payload); err != nil || len(payload.Levels) == 0 {
		ctx.JSON(http.StatusOK, response.Response{Code: 400, Msg: "请提交完整的世界配置"})
		return
	}
	levels := make([]levelConfig.LevelInfo, 0, len(payload.Levels))
	for _, world := range payload.Levels {
		ini := world.ServerIni
		if world.Uuid == "" || world.LevelName == nil || world.Leveldataoverride == nil || world.Modoverrides == nil ||
			ini.ServerPort == nil || ini.IsMaster == nil || ini.Name == nil || ini.Id == nil ||
			ini.EncodeUserPath == nil || ini.AuthenticationPort == nil || ini.MasterServerPort == nil {
			ctx.JSON(http.StatusOK, response.Response{Code: 400, Msg: "世界配置不完整，请刷新后重试"})
			return
		}
		if !validateLevelName(ctx, *world.LevelName) || !validateUUID(ctx, world.Uuid) {
			return
		}
		levels = append(levels, levelConfig.LevelInfo{
			Uuid: world.Uuid, LevelName: *world.LevelName,
			ServerIni: levelConfig.ServerIni{
				ServerPort: *ini.ServerPort, IsMaster: *ini.IsMaster, Name: *ini.Name, Id: *ini.Id,
				EncodeUserPath: *ini.EncodeUserPath, AuthenticationPort: *ini.AuthenticationPort, MasterServerPort: *ini.MasterServerPort,
			},
			Leveldataoverride: *world.Leveldataoverride, Modoverrides: *world.Modoverrides,
		})
	}
	err := h.levelService.UpdateLevels(clusterName, levels, generation)
	if err != nil {
		ctx.JSON(http.StatusOK, response.Response{
			Code: 500,
			Msg:  "update levels failed: " + err.Error(),
			Data: nil,
		})
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "update levels success",
		Data: nil,
	})
}
