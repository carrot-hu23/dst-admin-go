package handler

import (
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"net/url"
	"strconv"
	"strings"
)

func RegisterWebLinks(router *gin.RouterGroup, db *gorm.DB) {
	const path = "/api/web/link"
	router.GET(path, func(c *gin.Context) {
		var links []model.WebLink
		if err := db.Order("id").Find(&links).Error; err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithData(links, c)
	})
	router.POST(path, func(c *gin.Context) {
		var body struct{ Title, URL, Width, Height string }
		if c.ShouldBindJSON(&body) != nil || strings.TrimSpace(body.Title) == "" {
			response.FailWithMessage("请填写链接标题", c)
			return
		}
		u, err := url.Parse(strings.TrimSpace(body.URL))
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
			response.FailWithMessage("需要有效的 HTTP 或 HTTPS 地址", c)
			return
		}
		link := model.WebLink{Title: strings.TrimSpace(body.Title), Url: u.String(), Width: body.Width, Height: body.Height}
		if err = db.Create(&link).Error; err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithData(link, c)
	})
	router.DELETE(path, func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Query("ID"), 10, 64)
		if err != nil || id == 0 {
			response.FailWithMessage("无效的链接 ID", c)
			return
		}
		result := db.Delete(&model.WebLink{}, id)
		if result.Error != nil || result.RowsAffected == 0 {
			response.FailWithMessage("删除链接失败", c)
			return
		}
		response.OkWithMessage("success", c)
	})
}
