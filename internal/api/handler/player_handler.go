package handler

import (
	standardContext "context"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/player"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
)

type PlayerHandler struct {
	playerService *player.PlayerService
	gameProcess   game.Process
}

func NewPlayerHandler(playerService *player.PlayerService, gameProcess game.Process) *PlayerHandler {
	return &PlayerHandler{
		playerService: playerService,
		gameProcess:   gameProcess,
	}
}

func (p *PlayerHandler) GetPlayerList(ctx *gin.Context) {

	clusterName := context.GetClusterName(ctx)

	level := ctx.DefaultQuery("levelName", "Master")
	if !validateLevelName(ctx, level) {
		return
	}
	if !isValidLevelName(level) {
		ctx.JSON(400, gin.H{"code": 400, "msg": "invalid levelName"})
		return
	}
	list, err := p.playerService.GetPlayerList(ctx.Request.Context(), clusterName, level, p.gameProcess)
	playerResult(ctx, list, err)
}

func (p *PlayerHandler) GetPlayerAllList(ctx *gin.Context) {
	list, err := p.playerService.GetPlayerAllList(ctx.Request.Context(), context.GetClusterName(ctx), p.gameProcess)
	playerResult(ctx, list, err)
}

func playerResult(ctx *gin.Context, list []player.PlayerInfo, err error) {
	code, msg := 200, "success"
	if err != nil {
		code, msg = 500, err.Error()
		if errors.Is(err, player.ErrOffline) {
			code = 409
		}
		if len(list) > 0 {
			code = 206
		}
	}
	ctx.JSON(http.StatusOK, gin.H{"code": code, "msg": msg, "data": list})
}

func (p *PlayerHandler) PlayerAction(ctx *gin.Context) {
	var action player.Action
	if ctx.ShouldBindJSON(&action) != nil || !isValidLevelName(action.LevelName) {
		ctx.JSON(http.StatusOK, gin.H{"code": 400, "msg": "玩家操作参数无效"})
		return
	}
	if !validateLevelName(ctx, action.LevelName) {
		return
	}
	data, err := p.playerService.RunAction(ctx.Request.Context(), context.GetClusterName(ctx), action, p.gameProcess)
	if err != nil {
		code := 500
		switch {
		case errors.Is(err, player.ErrInvalidAction):
			code = 400
		case errors.Is(err, player.ErrOffline), errors.Is(err, player.ErrPlayerGone):
			code = 409
		case errors.Is(err, standardContext.DeadlineExceeded):
			code = 504
		}
		ctx.JSON(http.StatusOK, gin.H{"code": code, "msg": err.Error()})
		return
	}
	ctx.JSON(http.StatusOK, gin.H{"code": 200, "msg": "success", "data": data})
}

func (p *PlayerHandler) RegisterRoute(router *gin.RouterGroup) {
	player := router.Group("/api/game/8level/players")
	{
		player.GET("", p.GetPlayerList)
		player.GET("/all", p.GetPlayerAllList)
		player.POST("/action", p.PlayerAction)
	}
}
