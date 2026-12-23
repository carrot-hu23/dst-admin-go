package handler

import (
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/update"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

type UpdateHandler struct {
	updateService *update.Service
}

func NewUpdateHandler(update *update.Service) *UpdateHandler {
	return &UpdateHandler{
		updateService: update,
	}
}

func (h *UpdateHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/game/update", h.Update)
}

// Update 生成 swagger 文档注释
// @Summary 更新游戏
// @Description 更新游戏
// @Tags update
// @Success 200 {object} response.Response
// @Router /api/game/update [get]
func (h *UpdateHandler) Update(ctx *gin.Context) {

	clusterName := context.GetClusterName(ctx)

	clean := ctx.DefaultQuery("isDelete", "false")
	if clean != "true" && clean != "false" {
		response.FailWithMessage("isDelete 必须为布尔值", ctx)
		return
	}
	err := h.updateService.UpdateWithCleanup(clusterName, clean == "true")
	if err != nil {
		log.Println("更新游戏失败: ", err)
		ctx.JSON(http.StatusOK, response.Response{Code: 500, Msg: err.Error()})
		return
	}

	ctx.JSON(http.StatusOK, response.Response{
		Code: 200,
		Msg:  "update dst success",
		Data: nil,
	})
}
