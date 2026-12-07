package handler

import (
	"dst-admin-go/internal/pkg/response"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func validateLevelName(ctx *gin.Context, levelName string) bool {
	return validateWorldPathName(ctx, "levelName", levelName)
}

func validateUUID(ctx *gin.Context, uuid string) bool {
	return validateWorldPathName(ctx, "uuid", uuid)
}

func validateWorldPathName(ctx *gin.Context, fieldName, value string) bool {
	if value == "." || strings.ContainsAny(value, "/\\") || strings.Contains(value, "..") {
		ctx.AbortWithStatusJSON(http.StatusBadRequest, response.Response{
			Code: http.StatusBadRequest,
			Msg:  fieldName + " 不能为 .，且不能包含 /、\\ 或 ..",
		})
		return false
	}
	return true
}
