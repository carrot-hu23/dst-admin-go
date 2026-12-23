package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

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

		original, err := root.Open(name)
		if err != nil {
			return
		}
		defer original.Close()
		source, err := original.Stat()
		if err != nil || !source.Mode().IsRegular() {
			return
		}

		compressed, err := root.Open(name + ".gz")
		if err == nil {
			defer compressed.Close()
			info, err := compressed.Stat()
			if err == nil && info.Mode().IsRegular() && info.Size() > 0 && !info.ModTime().Before(source.ModTime()) {
				c.Abort()
				c.Header("Content-Encoding", "gzip")
				c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
				http.ServeContent(&gzipAssetWriter{ResponseWriter: c.Writer, precompressed: true}, c.Request, name, source.ModTime(), compressed)
				return
			}
		}

		c.Abort()
		writer := &gzipAssetWriter{ResponseWriter: c.Writer, head: c.Request.Method == http.MethodHead}
		defer func() {
			if err := writer.Close(); err != nil {
				_ = c.Error(err)
			}
		}()
		http.ServeContent(writer, c.Request, name, source.ModTime(), original)
	}
}

type gzipAssetWriter struct {
	http.ResponseWriter
	compressor    *gzip.Writer
	precompressed bool
	head          bool
	wroteHeader   bool
	expected      int64
	written       int64
	writeErr      error
}

func (w *gzipAssetWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if w.precompressed {
		if status != http.StatusOK {
			w.Header().Del("Content-Encoding")
			w.Header().Del("Content-Length")
		}
	} else if status == http.StatusOK {
		w.expected, _ = strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64)
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Encoding", "gzip")
		if !w.head {
			w.compressor = gzip.NewWriter(w.ResponseWriter)
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *gzipAssetWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.head {
		return len(data), nil
	}
	if w.compressor != nil {
		n, err := w.compressor.Write(data)
		w.written += int64(n)
		if err != nil {
			w.writeErr = err
		}
		return n, err
	}
	return w.ResponseWriter.Write(data)
}

func (w *gzipAssetWriter) Close() error {
	if w.compressor == nil {
		return nil
	}
	if w.writeErr != nil {
		return w.writeErr
	}
	if w.written != w.expected {
		return io.ErrUnexpectedEOF
	}
	return w.compressor.Close()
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
