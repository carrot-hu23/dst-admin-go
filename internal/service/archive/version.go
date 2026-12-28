package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

func fetchDstVersion(ctx context.Context, client *http.Client, endpoint string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return -1, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return -1, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return -1, fmt.Errorf("版本查询返回状态码 %d", resp.StatusCode)
	}
	const limit = 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return -1, err
	}
	if len(body) > limit {
		return -1, errors.New("版本响应过大")
	}
	version, err := strconv.ParseInt(strings.TrimSpace(string(body)), 10, 64)
	if err != nil || version <= 0 {
		return -1, errors.New("版本响应不是有效的正整数")
	}
	return version, nil
}

type versionCache struct {
	mu       sync.Mutex
	endpoint string
	value    int64
	updated  time.Time
	next     time.Time
	flight   chan struct{}
	client   *http.Client
	now      func() time.Time
}

func (c *versionCache) get(endpoint string) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	if c.endpoint != endpoint {
		c.endpoint = endpoint
		c.value = 0
		c.updated = time.Time{}
		c.next = time.Time{}
		c.flight = nil
	}
	value := int64(-1)
	if c.value > 0 && now.Sub(c.updated) < 30*time.Minute {
		value = c.value
	}
	if c.flight == nil && !now.Before(c.next) {
		done := make(chan struct{})
		c.flight = done
		go c.refresh(endpoint, done)
	}
	return value
}

func (c *versionCache) refresh(endpoint string, done chan struct{}) {
	value, err := fetchDstVersion(context.Background(), c.client, endpoint)
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(done)
	if c.endpoint != endpoint || c.flight != done {
		return
	}
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	c.flight = nil
	if err != nil {
		c.next = now.Add(30 * time.Second)
		return
	}
	c.value = value
	c.updated = now
	c.next = now.Add(5 * time.Minute)
}
