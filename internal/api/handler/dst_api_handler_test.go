package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type adTestTransport func(*http.Request) (*http.Response, error)

func (f adTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type adWaitingContext struct {
	context.Context
	waiting chan<- struct{}
}

func (c adWaitingContext) Done() <-chan struct{} {
	c.waiting <- struct{}{}
	return c.Context.Done()
}

func adTestRouter(h *DstApiHandler) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
	})
	h.RegisterRoute(router.Group(""))
	return router
}

func adTestRequest(router http.Handler, ctx context.Context) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/dst-static/ad/ad.json", nil).WithContext(ctx))
	return recorder
}

func adAssertResponse(t *testing.T, response *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("响应状态码不符合预期：得到 %d，期望 %d，响应体 %q", response.Code, status, response.Body.String())
	}
	if body != "" && response.Body.String() != body {
		t.Fatalf("响应内容不符合预期：得到 %q，期望 %q", response.Body.String(), body)
	}
}

func adWait(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("等待并发操作超时")
	}
}

func adReceive(t *testing.T, results <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("等待请求结果超时")
		return nil
	}
}

func TestDstAdCacheHitAndPublicRequest(t *testing.T) {
	var calls atomic.Int32
	requests := make(chan *http.Request, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		requests <- r.Clone(context.Background())
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Set-Cookie", "private=upstream")
		w.Header().Set("ETag", "private-etag")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("X-Upstream-Secret", "secret")
		fmt.Fprint(w, `{"ad":"公共广告"}`)
	}))
	defer server.Close()
	client := server.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("创建测试凭据容器失败：%v", err)
	}
	endpoint, err := url.Parse(server.URL + "/ad/ad.json")
	if err != nil {
		t.Fatalf("解析测试地址失败：%v", err)
	}
	jar.SetCookies(endpoint, []*http.Cookie{{Name: "stored", Value: "credential"}})
	client.Jar = jar
	endpoint.User = url.UserPassword("private", "password")
	h := NewDstApiHandler()
	if h.adCache == nil {
		t.Fatal("构造器未初始化广告缓存")
	}
	h.adCache = newDstAdCache(client, endpoint.String())
	if client.Jar != jar {
		t.Fatal("缓存不应修改注入的客户端")
	}
	router := adTestRouter(h)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/dst-static/ad/ad.json?token=private", nil)
		req.Header.Set("Cookie", "private=user")
		req.Header.Set("Authorization", "Bearer private")
		req.Header.Set("Proxy-Authorization", "Basic private")
		req.Header.Set("X-Api-Key", "private")
		req.Header.Set("Accept", "text/html")
		req.Header.Set("Referer", "https://private.example/")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		adAssertResponse(t, recorder, http.StatusOK, `{"ad":"公共广告"}`)
		if recorder.Header().Get("Content-Type") != "application/json; charset=utf-8" {
			t.Fatal("广告响应必须使用受控 JSON 内容类型")
		}
		if recorder.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("不得覆盖浏览器禁止缓存策略")
		}
		for _, key := range []string{"Set-Cookie", "ETag", "X-Upstream-Secret"} {
			if recorder.Header().Get(key) != "" {
				t.Fatalf("不应透传上游响应头：%s", key)
			}
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("命中缓存不应再次请求上游：实际请求 %d 次", calls.Load())
	}
	upstream := <-requests
	if upstream.Method != http.MethodGet || upstream.URL.Path != "/ad/ad.json" || upstream.URL.RawQuery != "" {
		t.Fatalf("应使用独立公共 GET 请求：%s %s", upstream.Method, upstream.URL.String())
	}
	for _, key := range []string{"Cookie", "Authorization", "Proxy-Authorization", "X-Api-Key", "Accept", "Referer", "Range", "If-None-Match"} {
		if upstream.Header.Get(key) != "" {
			t.Fatalf("上游不得接收用户请求头或凭据：%s", key)
		}
	}
}

func TestDstAdCacheConcurrentRequests(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 32)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			fmt.Fprint(w, `{"ad":1}`)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer unblock()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	router := adTestRouter(h)
	waiting := make(chan struct{}, 32)
	results := make(chan *httptest.ResponseRecorder, 32)
	for i := 0; i < 32; i++ {
		go func() {
			results <- adTestRequest(router, adWaitingContext{Context: context.Background(), waiting: waiting})
		}()
	}
	adWait(t, entered)
	for i := 0; i < 32; i++ {
		adWait(t, waiting)
	}
	if calls.Load() != 1 {
		t.Fatalf("并发请求未正确合并：实际请求 %d 次", calls.Load())
	}
	unblock()
	for i := 0; i < 32; i++ {
		adAssertResponse(t, adReceive(t, results), http.StatusOK, `{"ad":1}`)
	}
	if calls.Load() != 1 {
		t.Fatalf("并发请求完成后仍应只有一次上游调用：实际 %d 次", calls.Load())
	}
}

func TestDstAdCacheExpiryFailureAndRetry(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if fail.Load() {
			http.Error(w, "上游故障", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, `{"version":%d}`, n)
	}))
	defer server.Close()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	base := time.Unix(1700000000, 0)
	var elapsed atomic.Int64
	h.adCache.now = func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
	router := adTestRouter(h)
	request := func(status int, body string, count int32) {
		t.Helper()
		adAssertResponse(t, adTestRequest(router, context.Background()), status, body)
		if calls.Load() != count {
			t.Fatalf("上游请求次数不符合预期：得到 %d，期望 %d", calls.Load(), count)
		}
	}
	request(http.StatusOK, `{"version":1}`, 1)
	elapsed.Store(int64(5*time.Minute - time.Nanosecond))
	request(http.StatusOK, `{"version":1}`, 1)
	elapsed.Store(int64(5 * time.Minute))
	request(http.StatusOK, `{"version":2}`, 2)
	fail.Store(true)
	elapsed.Store(int64(10 * time.Minute))
	request(http.StatusOK, `{"version":2}`, 3)
	elapsed.Store(int64(10*time.Minute + 30*time.Second - time.Nanosecond))
	request(http.StatusOK, `{"version":2}`, 3)
	elapsed.Store(int64(10*time.Minute + 30*time.Second))
	request(http.StatusOK, `{"version":2}`, 4)
	elapsed.Store(int64(35*time.Minute - time.Second))
	request(http.StatusOK, `{"version":2}`, 5)
	elapsed.Store(int64(35 * time.Minute))
	request(http.StatusBadGateway, "", 5)
	h.adCache.mu.Lock()
	retained := h.adCache.body != nil
	h.adCache.mu.Unlock()
	if retained {
		t.Fatal("达到三十分钟上限后不应继续保留旧数据")
	}
	fail.Store(false)
	elapsed.Store(int64(35*time.Minute + 29*time.Second))
	request(http.StatusOK, `{"version":6}`, 6)
	elapsed.Store(int64(40*time.Minute + 29*time.Second - time.Nanosecond))
	request(http.StatusOK, `{"version":6}`, 6)
}

func TestDstAdCacheRejectsInvalidResponses(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "非JSON", status: http.StatusOK, body: "<html>失败</html>"},
		{name: "空响应", status: http.StatusOK},
		{name: "多个JSON", status: http.StatusOK, body: `{} {}`},
		{name: "超过大小上限", status: http.StatusOK, body: `"` + strings.Repeat("a", (256<<10)-1) + `"`},
		{name: "服务端错误", status: http.StatusInternalServerError, body: `{"error":true}`},
		{name: "资源不存在", status: http.StatusNotFound, body: `{}`},
		{name: "部分响应", status: http.StatusPartialContent, body: `{}`},
		{name: "条件响应", status: http.StatusNotModified},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			h := NewDstApiHandler()
			h.adCache = newDstAdCache(server.Client(), server.URL)
			base := time.Unix(1700000000, 0)
			var elapsed atomic.Int64
			h.adCache.now = func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
			router := adTestRouter(h)
			for i := 0; i < 2; i++ {
				adAssertResponse(t, adTestRequest(router, context.Background()), http.StatusBadGateway, "")
			}
			if calls.Load() != 1 {
				t.Fatalf("失败退避期内不应重复访问上游：实际 %d 次", calls.Load())
			}
			h.adCache.mu.Lock()
			cached := h.adCache.body != nil || !h.adCache.fetchedAt.IsZero()
			h.adCache.mu.Unlock()
			if cached {
				t.Fatal("失败响应不得被缓存为成功结果")
			}
			elapsed.Store(int64(30 * time.Second))
			adAssertResponse(t, adTestRequest(router, context.Background()), http.StatusBadGateway, "")
			if calls.Load() != 2 {
				t.Fatalf("退避结束后应重试：实际请求 %d 次", calls.Load())
			}
		})
	}
}

func TestDstAdCacheSizeBoundary(t *testing.T) {
	body := `"` + strings.Repeat("a", (256<<10)-2) + `"`
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	router := adTestRouter(h)
	for i := 0; i < 2; i++ {
		adAssertResponse(t, adTestRequest(router, context.Background()), http.StatusOK, body)
	}
	if calls.Load() != 1 {
		t.Fatal("恰好二百五十六 KiB 的合法 JSON 应可缓存")
	}
}

func TestDstAdCacheBypassesOtherRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	cases := []struct {
		method string
		path   string
		header string
	}{
		{method: http.MethodGet, path: "/ad/other.json"},
		{method: http.MethodGet, path: "/ad/ad.json/"},
		{method: http.MethodGet, path: "/Ad/ad.json"},
		{method: http.MethodGet, path: "//ad/ad.json"},
		{method: http.MethodPost, path: "/ad/ad.json"},
		{method: http.MethodHead, path: "/ad/ad.json"},
		{method: http.MethodOptions, path: "/ad/ad.json"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "Range"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "If-Range"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "If-Match"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "If-None-Match"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "If-Modified-Since"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "If-Unmodified-Since"},
		{method: http.MethodGet, path: "/ad/ad.json", header: "if-none-match"},
	}
	for _, test := range cases {
		t.Run(test.method+test.path+test.header, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(test.method, "/api/dst-static"+test.path, nil)
			c.Params = gin.Params{{Key: "filepath", Value: test.path}}
			if test.header != "" {
				c.Request.Header[test.header] = []string{""}
			}
			if h.serveCachedAd(c) {
				t.Fatal("非目标请求或条件变体应保留原代理路径")
			}
			if recorder.Body.Len() != 0 || len(recorder.Header()) != 0 {
				t.Fatal("绕过缓存时不应修改响应")
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatal("非目标请求不应进入广告缓存或访问广告上游")
	}
}

func TestDstAdCacheCancellationDoesNotCancelSharedFetch(t *testing.T) {
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			fmt.Fprint(w, `{"shared":true}`)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer unblock()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	router := adTestRouter(h)
	waiting := make(chan struct{}, 3)
	firstResults := make(chan *httptest.ResponseRecorder, 1)
	first, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	go func() {
		firstResults <- adTestRequest(router, adWaitingContext{Context: first, waiting: waiting})
	}()
	adWait(t, entered)
	adWait(t, waiting)
	secondResults := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		secondResults <- adTestRequest(router, adWaitingContext{Context: context.Background(), waiting: waiting})
	}()
	adWait(t, waiting)
	thirdResults := make(chan *httptest.ResponseRecorder, 1)
	third, cancelThird := context.WithCancel(context.Background())
	defer cancelThird()
	go func() {
		thirdResults <- adTestRequest(router, adWaitingContext{Context: third, waiting: waiting})
	}()
	adWait(t, waiting)
	cancelFirst()
	cancelThird()
	for _, results := range []<-chan *httptest.ResponseRecorder{firstResults, thirdResults} {
		if response := adReceive(t, results); response.Body.Len() != 0 {
			t.Fatalf("取消的等待者不应继续写入响应：%s", response.Body.String())
		}
	}
	unblock()
	adAssertResponse(t, adReceive(t, secondResults), http.StatusOK, `{"shared":true}`)
	adAssertResponse(t, adTestRequest(router, context.Background()), http.StatusOK, `{"shared":true}`)
	if calls.Load() != 1 {
		t.Fatalf("取消首个请求不应取消或重建共享查询：实际调用 %d 次", calls.Load())
	}
}

func TestDstAdCacheAlreadyCancelled(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	response := adTestRequest(adTestRouter(h), ctx)
	if response.Body.Len() != 0 || calls.Load() != 0 {
		t.Fatal("已取消的请求不应启动上游查询或写入响应")
	}
}

func TestDstAdCacheIndependentTimeoutAndTransportError(t *testing.T) {
	deadlines := make(chan time.Duration, 1)
	client := &http.Client{Transport: adTestTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			deadlines <- 0
		} else {
			deadlines <- time.Until(deadline)
		}
		return nil, context.DeadlineExceeded
	})}
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(client, "http://public.example/ad/ad.json")
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	router := adTestRouter(h)
	adAssertResponse(t, adTestRequest(router, ctx), http.StatusBadGateway, "")
	remaining := <-deadlines
	if remaining <= 0 || remaining > 2*time.Second {
		t.Fatalf("共享上游请求必须使用独立两秒超时：实际剩余 %v", remaining)
	}
	adAssertResponse(t, adTestRequest(router, ctx), http.StatusBadGateway, "")
	if len(deadlines) != 0 {
		t.Fatal("超时失败同样应进入三十秒退避")
	}
}

func TestDstAdCacheReadError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, `{}`)
	}))
	defer server.Close()
	h := NewDstApiHandler()
	h.adCache = newDstAdCache(server.Client(), server.URL)
	adAssertResponse(t, adTestRequest(adTestRouter(h), context.Background()), http.StatusBadGateway, "")
	h.adCache.mu.Lock()
	defer h.adCache.mu.Unlock()
	if h.adCache.body != nil {
		t.Fatal("读取失败的响应即使已有合法 JSON 也不得缓存")
	}
}
