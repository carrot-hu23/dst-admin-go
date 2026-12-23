package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestPrecompressedAssets(t *testing.T) {
	body := []byte(strings.Repeat("const message = '静态资源压缩测试';\n", 256))
	modified := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		asset      string
		sidecar    string
		encoding   string
		method     string
		rangeValue string
		condition  string
		status     int
		compressed bool
	}{
		{name: "缺少副本时压缩 JS", asset: "index.js", encoding: "gzip", compressed: true},
		{name: "缺少副本时压缩 CSS", asset: "index.css", encoding: "gzip", compressed: true},
		{name: "支持通配符", asset: "index.js", encoding: "*", compressed: true},
		{name: "优先已有副本", asset: "index.js", sidecar: "fresh", encoding: "gzip", compressed: true},
		{name: "过期副本动态压缩", asset: "index.js", sidecar: "stale", encoding: "gzip", compressed: true},
		{name: "空副本动态压缩", asset: "index.js", sidecar: "empty", encoding: "gzip", compressed: true},
		{name: "副本为目录时动态压缩", asset: "index.js", sidecar: "directory", encoding: "gzip", compressed: true},
		{name: "源文件为空", asset: "empty.js", encoding: "gzip", compressed: true},
		{name: "未协商时返回原文件", asset: "index.js"},
		{name: "不支持的编码返回原文件", asset: "index.js", encoding: "br"},
		{name: "明确禁用 gzip", asset: "index.js", encoding: "gzip;q=0, *;q=1"},
		{name: "已有副本但未协商", asset: "index.js", sidecar: "fresh"},
		{name: "不压缩图片", asset: "image.png", encoding: "gzip"},
		{name: "动态 HEAD", asset: "index.js", method: http.MethodHead, encoding: "gzip", compressed: true},
		{name: "预压缩 HEAD", asset: "index.js", sidecar: "fresh", method: http.MethodHead, encoding: "gzip", compressed: true},
		{name: "动态条件请求", asset: "index.js", encoding: "gzip", condition: "modified", status: http.StatusNotModified},
		{name: "预压缩条件请求", asset: "index.js", sidecar: "fresh", encoding: "gzip", condition: "modified", status: http.StatusNotModified},
		{name: "前置条件失败", asset: "index.js", encoding: "gzip", condition: "unmodified", status: http.StatusPreconditionFailed},
		{name: "预压缩前置条件失败", asset: "index.js", sidecar: "fresh", encoding: "gzip", condition: "unmodified", status: http.StatusPreconditionFailed},
		{name: "预压缩实体标签不匹配", asset: "index.js", sidecar: "fresh", encoding: "gzip", condition: "match", status: http.StatusPreconditionFailed},
		{name: "范围请求返回原始字节", asset: "index.js", encoding: "gzip", rangeValue: "bytes=0-9", status: http.StatusPartialContent},
		{name: "预压缩范围请求返回原始字节", asset: "index.js", sidecar: "fresh", encoding: "gzip", rangeValue: "bytes=0-9", status: http.StatusPartialContent},
		{name: "文件缺失", asset: "missing.js", encoding: "gzip", status: http.StatusNotFound},
		{name: "孤立副本不能替代源文件", asset: "missing.js", sidecar: "fresh", encoding: "gzip", status: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := body
			if tt.asset == "empty.js" {
				body = nil
			}
			root := t.TempDir()
			file := filepath.Join(root, tt.asset)
			if tt.asset != "missing.js" {
				if err := os.WriteFile(file, body, 0444); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(file, modified, modified); err != nil {
					t.Fatal(err)
				}
			}
			var sidecar bytes.Buffer
			if tt.sidecar != "" {
				if tt.sidecar == "directory" {
					if err := os.Mkdir(file+".gz", 0755); err != nil {
						t.Fatal(err)
					}
				} else {
					if tt.sidecar != "empty" {
						writer := gzip.NewWriter(&sidecar)
						writer.Name = "precompressed.js"
						if _, err := writer.Write(body); err != nil {
							t.Fatal(err)
						}
						if err := writer.Close(); err != nil {
							t.Fatal(err)
						}
					}
					if err := os.WriteFile(file+".gz", sidecar.Bytes(), 0444); err != nil {
						t.Fatal(err)
					}
					stamp := modified.Add(time.Second)
					if tt.sidecar == "stale" {
						stamp = modified.Add(-time.Second)
					}
					if err := os.Chtimes(file+".gz", stamp, stamp); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := os.Chmod(root, 0555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(root, 0755); err != nil {
					t.Error(err)
				}
			})
			router := gin.New()
			assets := router.Group("/assets", func(c *gin.Context) {
				c.Header("Cache-Control", "public, max-age=30672000")
			}, precompressedAssets(http.Dir(root)))
			assets.Static("", root)
			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			request := httptest.NewRequest(method, "/assets/"+tt.asset, nil)
			request.Header.Set("Accept-Encoding", tt.encoding)
			request.Header.Set("Range", tt.rangeValue)
			switch tt.condition {
			case "modified":
				request.Header.Set("If-Modified-Since", modified.Format(http.TimeFormat))
			case "match":
				request.Header.Set("If-Match", `"missing"`)
			case "unmodified":
				request.Header.Set("If-Unmodified-Since", modified.Add(-time.Hour).Format(http.TimeFormat))
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			status := tt.status
			if status == 0 {
				status = http.StatusOK
			}
			if response.Code != status {
				t.Fatalf("状态码 = %d，期望 %d", response.Code, status)
			}
			if strings.HasSuffix(tt.asset, ".js") || strings.HasSuffix(tt.asset, ".css") {
				if !strings.Contains(response.Header().Get("Vary"), "Accept-Encoding") {
					t.Fatal("缺少编码协商缓存标记")
				}
			}
			if status == http.StatusNotFound || status == http.StatusPreconditionFailed {
				if response.Header().Get("Content-Encoding") != "" {
					t.Fatal("错误响应不应携带压缩编码")
				}
				if status == http.StatusPreconditionFailed {
					if length := response.Header().Get("Content-Length"); length != "" && length != "0" {
						t.Fatalf("412 不应声明副本长度：%s", length)
					}
					if response.Body.Len() != 0 {
						t.Fatal("412 不应发送资源内容")
					}
				}
				return
			}
			if response.Header().Get("Cache-Control") != "public, max-age=30672000" {
				t.Fatal("静态资源缓存策略被改变")
			}
			if response.Header().Get("Last-Modified") != modified.Format(http.TimeFormat) {
				t.Fatal("源文件修改时间不匹配")
			}
			if status == http.StatusNotModified {
				if response.Body.Len() != 0 {
					t.Fatal("304 响应不应有响应体")
				}
				return
			}
			if got := response.Header().Get("Content-Encoding"); (got == "gzip") != tt.compressed {
				t.Fatalf("Content-Encoding = %q，期望 gzip = %v", got, tt.compressed)
			}
			if contentType := response.Header().Get("Content-Type"); tt.compressed {
				if strings.HasSuffix(tt.asset, ".js") && !strings.Contains(contentType, "javascript") {
					t.Fatalf("JS 类型错误：%q", contentType)
				}
				if strings.HasSuffix(tt.asset, ".css") && !strings.Contains(contentType, "text/css") {
					t.Fatalf("CSS 类型错误：%q", contentType)
				}
			}
			if method == http.MethodHead {
				if response.Body.Len() != 0 {
					t.Fatal("HEAD 响应不应有响应体")
				}
				return
			}
			if length := response.Header().Get("Content-Length"); length != "" && length != strconv.Itoa(response.Body.Len()) {
				t.Fatalf("Content-Length = %s，实际长度 %d", length, response.Body.Len())
			}
			got := response.Body.Bytes()
			if tt.compressed {
				if tt.sidecar == "fresh" && !bytes.Equal(got, sidecar.Bytes()) {
					t.Fatal("未直接使用预压缩副本")
				}
				if len(body) > 0 && len(got) >= len(body) {
					t.Fatal("压缩未减小测试资源大小")
				}
				reader, err := gzip.NewReader(bytes.NewReader(got))
				if err != nil {
					t.Fatal(err)
				}
				got, err = io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
				if err := reader.Close(); err != nil {
					t.Fatal(err)
				}
			}
			want := body
			if tt.rangeValue != "" {
				want = body[:10]
			}
			if !bytes.Equal(got, want) {
				t.Fatal("响应内容与源文件不一致")
			}
		})
	}
}

func TestGzipAssetHTTPResponse(t *testing.T) {
	root := t.TempDir()
	body := []byte(strings.Repeat("export const value = 123;\n", 4096))
	if err := os.WriteFile(filepath.Join(root, "index.js"), body, 0444); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.Group("/assets", precompressedAssets(http.Dir(root))).Static("", root)
	server := httptest.NewServer(router)
	defer server.Close()
	request, err := http.NewRequest(http.MethodGet, server.URL+"/assets/index.js", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept-Encoding", "gzip")
	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("响应状态或编码错误：%d %q", response.StatusCode, response.Header.Get("Content-Encoding"))
	}
	reader, err := gzip.NewReader(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatal("实际 HTTP 传输后内容不一致")
	}
}

func TestGzipAssetWriterRejectsShortRead(t *testing.T) {
	response := httptest.NewRecorder()
	response.Header().Set("Content-Length", "100")
	writer := &gzipAssetWriter{ResponseWriter: response}
	writer.WriteHeader(http.StatusOK)
	if _, err := writer.Write([]byte("incomplete")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != io.ErrUnexpectedEOF {
		t.Fatalf("短读错误 = %v，期望 %v", err, io.ErrUnexpectedEOF)
	}
	reader, err := gzip.NewReader(bytes.NewReader(response.Body.Bytes()))
	if err != nil {
		return
	}
	defer reader.Close()
	if _, err := io.ReadAll(reader); err == nil {
		t.Fatal("短读不能生成可正常解压的残缺资源")
	}
}

func TestAcceptsGzip(t *testing.T) {
	tests := []struct {
		headers []string
		want    bool
	}{
		{nil, false},
		{[]string{"br, gzip"}, true},
		{[]string{"GZIP; q=0.5"}, true},
		{[]string{"*"}, true},
		{[]string{"*;q=0"}, false},
		{[]string{"*;q=1", "gzip;q=0"}, false},
		{[]string{"gzip;q=0", "*;q=1"}, false},
		{[]string{"gzip;q=invalid"}, false},
		{[]string{"gzip;q=1.5"}, false},
		{[]string{"gzip;q=-1"}, false},
		{[]string{"br"}, false},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.headers, ","), func(t *testing.T) {
			if got := acceptsGzip(tt.headers); got != tt.want {
				t.Fatalf("acceptsGzip(%q) = %v，期望 %v", tt.headers, got, tt.want)
			}
		})
	}
}
