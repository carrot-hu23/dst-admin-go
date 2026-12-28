package autocheck

import (
	"context"
	"dst-admin-go/internal/config"
	"dst-admin-go/internal/model"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/dstConfig"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type revisionConfig struct {
	dstConfig.Config
	dir string
}

func (c revisionConfig) GetDstConfig(string) (dstConfig.DstConfig, error) {
	return dstConfig.DstConfig{Force_install_dir: c.dir}, nil
}

func TestRevisionRequiresLiveValidVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "version.txt"), []byte("768736"), 0600); err != nil {
		t.Fatal(err)
	}
	paths, err := archive.NewPathResolver(revisionConfig{dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{paths: paths}
	previous := config.Cfg
	t.Cleanup(func() { config.Cfg = previous })
	for _, tt := range []struct {
		name       string
		status     int
		body, want string
		failure    bool
	}{
		{"新版本", 200, "768999", "768999", false},
		{"当前版本", 200, "768736", "", false},
		{"旧版本", 200, "768000", "", false},
		{"无效版本", 200, "-1", "", true},
		{"错误页面", 200, "error", "", true},
		{"上游错误", 503, "768999", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			config.Cfg = &config.Config{DstVersionUrl: server.URL}
			value, err := service.revision(context.Background(), model.AutoCheck{}, "")
			if value != tt.want || (err != nil) != tt.failure {
				t.Fatalf("版本=%q 错误=%v", value, err)
			}
		})
	}
}

func TestRevisionHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "version.txt"), []byte("768736"), 0600); err != nil {
		t.Fatal(err)
	}
	paths, err := archive.NewPathResolver(revisionConfig{dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	previous := config.Cfg
	defer func() { config.Cfg = previous }()
	config.Cfg = &config.Config{DstVersionUrl: "http://127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	value, err := (&Service{paths: paths}).revision(ctx, model.AutoCheck{}, "")
	if value != "" || err == nil {
		t.Fatalf("取消后仍返回更新版本：%q %v", value, err)
	}
}
