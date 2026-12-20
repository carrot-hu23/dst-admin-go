package api

import (
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// Fall through to Gin's static handler for old builds and identity responses.
func precompressedAssets(root http.Dir) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := c.Param("filepath")
		if ext := path.Ext(name); ext != ".js" && ext != ".css" {
			return
		}
		c.Writer.Header().Add("Vary", "Accept-Encoding")
		if c.GetHeader("Range") != "" || !acceptsGzip(c.Request.Header.Values("Accept-Encoding")) {
			return
		}

		compressed, err := root.Open(name + ".gz")
		if err != nil {
			return
		}
		defer compressed.Close()
		info, err := compressed.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return
		}
		original, err := root.Open(name)
		if err != nil {
			return
		}
		source, err := original.Stat()
		original.Close()
		if err != nil || !source.Mode().IsRegular() || info.ModTime().Before(source.ModTime()) {
			return
		}

		c.Abort()
		c.Header("Content-Encoding", "gzip")
		c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
		http.ServeContent(c.Writer, c.Request, name, source.ModTime(), compressed)
	}
}

// An explicit gzip preference takes precedence over the wildcard, including q=0.
func acceptsGzip(headers []string) bool {
	wildcard := false
	for _, header := range headers {
		for _, entry := range strings.Split(header, ",") {
			coding, params, weighted := strings.Cut(entry, ";")
			coding = strings.TrimSpace(coding)
			if coding != "*" && !strings.EqualFold(coding, "gzip") {
				continue
			}
			accepted := true
			if weighted {
				key, value, _ := strings.Cut(params, "=")
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				accepted = strings.EqualFold(strings.TrimSpace(key), "q") && err == nil && q > 0 && q <= 1
			}
			if coding != "*" {
				return accepted
			}
			wildcard = accepted
		}
	}
	return wildcard
}
