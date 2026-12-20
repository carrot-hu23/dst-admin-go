package mod

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const ThumbnailPath = "/api/mod/thumbnail/"

var thumbnailKey = regexp.MustCompile(`^[a-f0-9]{64}$`)

type thumbnailJob struct {
	key, source string
}

type ThumbnailCache struct {
	dir     string
	jobs    chan thumbnailJob
	pending sync.Map // true 表示正在下载，false 表示失败后的冷却期
}

func newThumbnailCache(dataDir string) *ThumbnailCache {
	c := &ThumbnailCache{
		dir:  filepath.Join(dataDir, "mod-thumbnails"),
		jobs: make(chan thumbnailJob, 256),
	}
	for i := 0; i < 4; i++ {
		go c.worker()
	}
	return c
}

func thumbnailID(source string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
}

// URL 只接受面板已知的 Steam 预览图。列表请求不等待下载，也不向浏览器暴露下载代理。
func (c *ThumbnailCache) URL(source string) string {
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path == "" {
		return ""
	}
	switch u.Host {
	case "images.steamusercontent.com", "steamuserimages-a.akamaihd.net":
	default:
		return ""
	}
	key := thumbnailID(source)
	if info, err := os.Stat(filepath.Join(c.dir, key)); err == nil && info.Mode().IsRegular() {
		return ThumbnailPath + key
	}
	if active, loaded := c.pending.LoadOrStore(key, true); loaded {
		if !active.(bool) {
			return ""
		}
	} else {
		select {
		case c.jobs <- thumbnailJob{key, source}:
		default:
			c.pending.Delete(key)
			return ""
		}
	}
	return ThumbnailPath + key
}

func (c *ThumbnailCache) worker() {
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for job := range c.jobs {
		if err := c.download(client, job); err != nil {
			c.pending.Store(job.key, false)
			time.AfterFunc(5*time.Minute, func() { c.pending.Delete(job.key) })
			continue
		}
		c.pending.Delete(job.key)
	}
}

func (c *ThumbnailCache) download(client *http.Client, job thumbnailJob) error {
	resp, err := client.Get(job.source)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const limit = 512 << 10
	if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
		return fmt.Errorf("invalid thumbnail response: %d, %d bytes", resp.StatusCode, resp.ContentLength)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return fmt.Errorf("invalid thumbnail body")
	}
	switch http.DetectContentType(data) {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
	default:
		return fmt.Errorf("unsupported thumbnail format")
	}
	if err := os.MkdirAll(c.dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".thumb-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), filepath.Join(c.dir, job.key))
}

func (c *ThumbnailCache) Serve(w http.ResponseWriter, r *http.Request, key string) {
	w.Header().Set("Cache-Control", "no-store")
	if !thumbnailKey.MatchString(key) {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(filepath.Join(c.dir, key))
	if err != nil {
		if active, ok := c.pending.Load(key); ok && active.(bool) {
			w.WriteHeader(http.StatusAccepted)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	defer file.Close()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, key, time.Time{}, file)
}

func (c *ThumbnailCache) warm(images []string) {
	// 仅清理已经不再被订阅引用的旧图，避免离线启动时丢失本地图片。
	used := make(map[string]bool, len(images))
	for _, img := range images {
		used[thumbnailID(img)] = true
		c.URL(img)
	}
	entries, _ := os.ReadDir(c.dir)
	cutoff := time.Now().AddDate(0, 0, -30)
	for _, entry := range entries {
		if used[entry.Name()] || !thumbnailKey.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(c.dir, entry.Name()))
		}
	}
}
