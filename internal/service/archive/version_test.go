package archive

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFetchDstVersion(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
		want   int64
	}{
		{"有效版本", 200, "768999", 768999},
		{"首尾空白", 200, " 768999\r\n", 768999},
		{"错误状态", 503, "768999", -1},
		{"非法响应", 200, "<html>error</html>", -1},
		{"空响应", 200, "", -1},
		{"零版本", 200, "0", -1},
		{"负数", 200, "-1", -1},
		{"溢出", 200, "99999999999999999999999", -1},
		{"超长响应", 200, strings.Repeat("1", 1025), -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			value, err := fetchDstVersion(context.Background(), server.Client(), server.URL)
			if value != tt.want || (err != nil) != (tt.want < 0) {
				t.Fatalf("版本=%d 错误=%v，期望=%d", value, err, tt.want)
			}
		})
	}
}

func TestFetchDstVersionCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := fetchDstVersion(ctx, server.Client(), server.URL); done <- err }()
	<-started
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("取消应返回错误")
		}
	case <-time.After(time.Second):
		t.Fatal("版本查询没有响应取消")
	}
}

func waitVersionRefresh(t *testing.T, cache *versionCache) {
	t.Helper()
	cache.mu.Lock()
	done := cache.flight
	cache.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("后台刷新未完成")
		}
	}
}

func TestVersionCache(t *testing.T) {
	var requests atomic.Int32
	var fail atomic.Bool
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		<-release
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		_, _ = io.WriteString(w, "768999")
	}))
	defer server.Close()
	var once sync.Once
	defer once.Do(func() { close(release) })
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	cache := &versionCache{client: server.Client(), now: func() time.Time { return time.Unix(clock.Load(), 0) }}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := cache.get(server.URL); got != -1 {
				t.Errorf("首次应为未知版本，得到 %d", got)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("面板等待了外部版本响应")
	}
	once.Do(func() { close(release) })
	waitVersionRefresh(t, cache)
	if got := cache.get(server.URL); got != 768999 || requests.Load() != 1 {
		t.Fatalf("缓存=%d 请求=%d", got, requests.Load())
	}
	fail.Store(true)
	clock.Add(301)
	if got := cache.get(server.URL); got != 768999 {
		t.Fatal("刷新期间应保留成功值")
	}
	waitVersionRefresh(t, cache)
	for i := 0; i < 10; i++ {
		cache.get(server.URL)
	}
	if requests.Load() != 2 {
		t.Fatal("失败未退避")
	}
	clock.Add(31)
	cache.get(server.URL)
	waitVersionRefresh(t, cache)
	if requests.Load() != 3 {
		t.Fatal("退避后没有重试")
	}
	clock.Add(1800)
	if got := cache.get(server.URL); got != -1 {
		t.Fatalf("过期值仍被显示：%d", got)
	}
	waitVersionRefresh(t, cache)
}

func TestVersionCacheEndpointIsolation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			_, _ = fmt.Fprint(w, "100")
			return
		}
		_, _ = fmt.Fprint(w, "200")
	}))
	defer server.Close()
	cache := &versionCache{client: server.Client()}
	cache.get(server.URL + "/old")
	waitVersionRefresh(t, cache)
	if got := cache.get(server.URL + "/new"); got != -1 {
		t.Fatalf("新地址复用了旧版本：%d", got)
	}
	waitVersionRefresh(t, cache)
	if got := cache.get(server.URL + "/new"); got != 200 {
		t.Fatalf("新版本=%d", got)
	}
}
