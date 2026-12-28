package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type DstHomeDetailParam struct {
	RowId  string `json:"rowId"`
	Region string `json:"region"`
}

func NewDstHomeDetailParam() *DstHomeDetailParam {
	return &DstHomeDetailParam{}
}

type DstHomeServerParam struct {
	Page           int    `json:"page"`
	Paginate       int    `json:"paginate"`
	SortType       string `json:"sort_type"`
	SortWay        int    `json:"sort_way"`
	Search_type    int    `json:"search_type"`
	Search_content string `json:"search_content"`
	Mode           string `json:"mode"`
	Mod            int    `json:"mod"`
	Season         string `json:"season"`
	Pvp            int    `json:"pvp"`
	Password       int    `json:"password"`
	World          int    `json:"world"`
	Playerpercent  string `json:"playerpercent"`
}

func NewDstHomeServerParam() *DstHomeServerParam {
	return &DstHomeServerParam{}
}

type DstApiHandler struct {
	adCache *dstAdCache
}

type dstAdCache struct {
	mu         sync.Mutex
	client     *http.Client
	endpoint   string
	now        func() time.Time
	body       []byte
	fetchedAt  time.Time
	retryAfter time.Time
	inflight   chan struct{}
}

func newDstAdCache(client *http.Client, endpoint string) *dstAdCache {
	publicClient := *client
	publicClient.Jar = nil
	return &dstAdCache{
		client:   &publicClient,
		endpoint: endpoint,
		now:      time.Now,
	}
}

func NewDstApiHandler() *DstApiHandler {
	return &DstApiHandler{
		adCache: newDstAdCache(&http.Client{Timeout: 2 * time.Second},
			"https://gitee.com/hhhuhu23/dst-static/raw/master/ad/ad.json"),
	}
}

func (a *dstAdCache) get(ctx context.Context) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.mu.Lock()
		now := a.now()
		if a.body != nil && now.Sub(a.fetchedAt) >= 30*time.Minute {
			a.body = nil
		}
		if a.body != nil && now.Sub(a.fetchedAt) < 5*time.Minute {
			body := a.body
			a.mu.Unlock()
			return body, nil
		}
		if now.Before(a.retryAfter) {
			body := a.body
			a.mu.Unlock()
			if body != nil {
				return body, nil
			}
			return nil, fmt.Errorf("广告上游暂不可用")
		}
		done := a.inflight
		if done == nil {
			done = make(chan struct{})
			a.inflight = done
			go a.refresh(done)
		}
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
	}
}

func (a *dstAdCache) refresh(done chan struct{}) {
	body, err := a.fetch()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil {
		a.body = body
		a.fetchedAt = a.now()
		a.retryAfter = time.Time{}
	} else {
		a.retryAfter = a.now().Add(30 * time.Second)
	}
	a.inflight = nil
	close(done)
}

func (a *dstAdCache) fetch() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.URL.User = nil
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("广告上游状态码异常: %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (256<<10)+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 256<<10 || !json.Valid(body) {
		return nil, fmt.Errorf("广告上游内容无效")
	}
	return body, nil
}

func (h *DstApiHandler) serveCachedAd(c *gin.Context) bool {
	if h.adCache == nil || c.Request.Method != http.MethodGet || c.Param("filepath") != "/ad/ad.json" {
		return false
	}
	for key := range c.Request.Header {
		key = strings.ToLower(key)
		if key == "range" || strings.HasPrefix(key, "if-") {
			return false
		}
	}
	body, err := h.adCache.get(c.Request.Context())
	if c.Request.Context().Err() != nil {
		return true
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"error": "Failed to fetch resource"})
		return true
	}
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	c.Header("Access-Control-Allow-Headers", "Origin, Content-Type")
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
	return true
}

func (h *DstApiHandler) RegisterRoute(router *gin.RouterGroup) {

	router.POST("/api/dst/home/server", h.GetDstHomeServerList)
	router.POST("/api/dst/home/server/detail", h.GetDstHomeDetailList)

	router.GET("/api/dst/home/server2", h.GetDstHomeServerList2)
	router.GET("/api/dst/home/server/detail2", h.GetDstHomeDetailList2)
	// 配置路由
	router.Any("/api/dst-static/*filepath", h.GiteeProxy)

}

// 获取第三方饥荒服务器
func (h *DstApiHandler) GetDstHomeServerList(c *gin.Context) {

	// response, err := http.Get("https://dst.liuyh.com/index/serverlist/getserverlist.html")
	// if err != nil || response.StatusCode != http.StatusOK {
	// 	c.Status(http.StatusServiceUnavailable)
	// 	return
	// }

	param := NewDstHomeServerParam()
	err := c.ShouldBind(param)
	if err != nil {
		log.Println("参数解析错误", err)
	}

	query_data := map[string]any{}
	query_data["page"] = param.Page
	query_data["paginate"] = param.Paginate
	query_data["sort_type"] = param.SortType
	query_data["sort_way"] = param.SortWay
	query_data["search_type"] = param.Search_type
	if param.Search_content != "" {
		query_data["search_content"] = param.Search_content
	}
	if param.Mode != "" {
		query_data["mode"] = param.Mode
	}
	if param.Season != "" {
		query_data["season"] = param.Season
	}
	if param.Pvp != -1 {
		query_data["pvp"] = param.Pvp
	}
	if param.Mod != -1 {
		query_data["mod"] = param.Mod
	}
	if param.Password != -1 {
		query_data["password"] = param.Password
	}
	if param.World != -1 {
		query_data["world"] = param.World
	}
	if param.Playerpercent != "" {
		query_data["playerpercent"] = param.Playerpercent
	}

	bytesData, err := json.Marshal(query_data)
	log.Println("param", string(bytesData))

	if err != nil {
		log.Println("josn 解析异常")
	}

	b_reader := bytes.NewReader(bytesData)

	url := "http://dst.liuyh.com/index/serverlist/getserverlist.html"
	req, _ := http.NewRequest("POST", url, b_reader)
	// 比如说设置个token
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")

	response, err := (&http.Client{}).Do(req)
	if err != nil || response.StatusCode != http.StatusOK {
		c.Status(http.StatusServiceUnavailable)
		return
	}

	reader := response.Body
	contentLength := response.ContentLength
	contentType := response.Header.Get("Content-Type")

	extraHeaders := map[string]string{
		//"Content-Disposition": `attachment; filename="gopher.png"`,
		"X-Requested-With": "XMLHttpRequest",
	}

	c.DataFromReader(http.StatusOK, contentLength, contentType, reader, extraHeaders)
}

// 获取第三方饥荒服务器详情
func (h *DstApiHandler) GetDstHomeDetailList(c *gin.Context) {

	param := NewDstHomeDetailParam()
	err := c.ShouldBind(param)
	if err != nil {
		log.Println("参数解析错误", err)
	}

	bytesData, err := json.Marshal(param)
	if err != nil {
		log.Println("josn 解析异常")
	}

	b_reader := bytes.NewReader(bytesData)

	url := "http://dst.liuyh.com/index/serverlist/getserverdetail.html"
	req, _ := http.NewRequest("POST", url, b_reader)
	// 比如说设置个token
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Content-Type", "application/json")

	response, err := (&http.Client{}).Do(req)
	if err != nil || response.StatusCode != http.StatusOK {
		c.Status(http.StatusServiceUnavailable)
		return
	}

	reader := response.Body
	contentLength := response.ContentLength
	contentType := response.Header.Get("Content-Type")

	extraHeaders := map[string]string{
		//"Content-Disposition": `attachment; filename="gopher.png"`,
		"X-Requested-With": "XMLHttpRequest",
	}

	c.DataFromReader(http.StatusOK, contentLength, contentType, reader, extraHeaders)
}

func (h *DstApiHandler) GetDstHomeServerList2(ctx *gin.Context) {

	originalURL := "https://api.dstserverlist.top/api/list"
	u, err := url.Parse(originalURL)
	if err != nil {
		fmt.Println("Failed to parse URL:", err)
		return
	}

	// 构建参数
	params := url.Values{}
	params.Add("page", ctx.DefaultQuery("current", "1"))
	params.Add("pageCount", ctx.DefaultQuery("pageSize", "10"))
	params.Add("name", ctx.Query("Name"))

	// 将参数编码为查询字符串
	queryString := params.Encode()

	// 将查询字符串附加到原始URL
	u.RawQuery = queryString

	// 获取新的URL字符串
	newURL := u.String()

	req, _ := http.NewRequest("POST", newURL, nil)
	// 比如说设置个token
	req.Header.Set("Content-Type", "application/json")

	response, err := (&http.Client{}).Do(req)
	if err != nil || response.StatusCode != http.StatusOK {
		ctx.Status(http.StatusServiceUnavailable)
		return
	}

	reader := response.Body
	contentLength := response.ContentLength
	contentType := response.Header.Get("Content-Type")

	extraHeaders := map[string]string{
		//"Content-Disposition": `attachment; filename="gopher.png"`,
		//"X-Requested-With": "XMLHttpRequest",
	}
	ctx.DataFromReader(http.StatusOK, contentLength, contentType, reader, extraHeaders)

}

func (h *DstApiHandler) GetDstHomeDetailList2(ctx *gin.Context) {

	originalURL := "https://api.dstserverlist.top/api/details/" + ctx.Query("rowId")

	req, _ := http.NewRequest("POST", originalURL, nil)
	// 比如说设置个token
	req.Header.Set("Content-Type", "application/json")

	response, err := (&http.Client{}).Do(req)
	if err != nil || response.StatusCode != http.StatusOK {
		ctx.Status(http.StatusServiceUnavailable)
		return
	}

	reader := response.Body
	contentLength := response.ContentLength
	contentType := response.Header.Get("Content-Type")

	extraHeaders := map[string]string{
		//"Content-Disposition": `attachment; filename="gopher.png"`,
		//"X-Requested-With": "XMLHttpRequest",
	}
	ctx.DataFromReader(http.StatusOK, contentLength, contentType, reader, extraHeaders)

}

func (h *DstApiHandler) GiteeProxy(c *gin.Context) {
	if h.serveCachedAd(c) {
		return
	}
	// 获取路径参数
	filePath := c.Param("filepath")

	// 处理路径前缀的斜杠（Gin 的路径参数会保留斜杠）
	if len(filePath) > 0 && filePath[0] == '/' {
		filePath = filePath[1:]
	}

	// 构建目标 URL
	targetURL := "https://gitee.com/hhhuhu23/dst-static/raw/master/" + filePath

	// 创建带超时的 HTTP 客户端
	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	// 创建代理请求
	req, err := http.NewRequest(c.Request.Method, targetURL, c.Request.Body)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to create request",
		})
		return
	}

	// 复制请求头
	for key, values := range c.Request.Header {
		for _, value := range values {
			// 排除 Host 头，避免影响转发
			if key == "Host" || key == "Referer" {
				continue
			}
			req.Header.Add(key, value)
		}
	}

	// 发送请求
	resp, err := client.Do(req)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{
			"error": "Failed to fetch resource",
		})
		return
	}
	defer resp.Body.Close()

	// 设置 CORS 头
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	c.Header("Access-Control-Allow-Headers", "Origin, Content-Type")

	// 复制响应头
	for key, values := range resp.Header {
		// Keep the panel's cache policy for browsers and shared caches.
		switch http.CanonicalHeaderKey(key) {
		case "Cache-Control", "Expires", "Surrogate-Control", "Cdn-Cache-Control", "Cloudflare-Cdn-Cache-Control":
			continue
		}
		for _, value := range values {
			c.Header(key, value)
		}
	}

	// 设置状态码
	c.Status(resp.StatusCode)

	// 复制响应体
	if _, err := io.Copy(c.Writer, resp.Body); err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to stream response",
		})
	}
}
