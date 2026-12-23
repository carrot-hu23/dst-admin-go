package handler

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/autocheck"
	"net/http"

	"github.com/gin-gonic/gin"
)

type AutoCheckHandler struct{ service *autocheck.Service }

func NewAutoCheckHandler(service *autocheck.Service) *AutoCheckHandler {
	return &AutoCheckHandler{service: service}
}

func (h *AutoCheckHandler) RegisterRoute(router *gin.RouterGroup) {
	router.GET("/api/auto/check2", h.list)
	router.POST("/api/auto/check2", h.save)
}

func (h *AutoCheckHandler) list(ctx *gin.Context) {
	rows, err := h.service.List(context.GetClusterName(ctx), ctx.Query("checkType"))
	if err != nil {
		response.FailWithMessage(err.Error(), ctx)
		return
	}
	response.OkWithData(rows, ctx)
}

func (h *AutoCheckHandler) save(ctx *gin.Context) {
	var input struct {
		ClusterName  string `json:"clusterName"`
		CheckType    string `json:"checkType"`
		Uuid         string `json:"uuid"`
		Interval     int    `json:"interval"`
		Announcement string `json:"announcement"`
		Times        int    `json:"times"`
		Sleep        int    `json:"sleep"`
		Enable       *int   `json:"enable"`
	}
	if err := ctx.ShouldBindJSON(&input); err != nil || input.Enable == nil {
		ctx.JSON(http.StatusOK, response.Response{Code: 400, Msg: "自动检查参数错误"})
		return
	}

	row, err := h.service.Save(context.GetClusterName(ctx), model.AutoCheck{
		ClusterName: input.ClusterName, CheckType: input.CheckType, Uuid: input.Uuid,
		Enable: *input.Enable, Interval: input.Interval, Announcement: input.Announcement,
		Times: input.Times, Sleep: input.Sleep,
	})
	if err != nil {
		response.FailWithMessage(err.Error(), ctx)
		return
	}
	response.OkWithData(row, ctx)
}
