package handler

import (
	"bytes"
	"dst-admin-go/internal/pkg/context"
	"dst-admin-go/internal/pkg/response"
	"dst-admin-go/internal/service/backup"
	"dst-admin-go/internal/service/levelConfig"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// Only installed template directories are offered. A stock forest and caves
// can also be prepared from the same files bundled with the server.
const standardTemplate = "森林和洞穴"

func installedTemplates() (map[string]string, error) {
	result := map[string]string{}
	if regularFile("static/Master/server.ini") && regularFile("static/Caves/server.ini") {
		result[standardTemplate] = ""
	}
	entries, err := os.ReadDir("static/preinstall")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		root := filepath.Join("static/preinstall", e.Name())
		if regularFile(filepath.Join(root, "Master", "server.ini")) && regularFile(filepath.Join(root, "cluster.ini")) {
			result[e.Name()] = root
		}
	}
	return result, nil
}

func regularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func copyTemplate(src, dst string) error {
	// CopyFS refuses to overwrite and only the staged tree is ever modified.
	if err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return fmt.Errorf("不支持的模板文件 %s", path)
		}
		return nil
	}); err != nil {
		return err
	}
	return os.CopyFS(dst, os.DirFS(src))
}

func prepareTemplate(src, current, stage string) error {
	if src == "" {
		for _, world := range []string{"Master", "Caves"} {
			if err := copyTemplate(filepath.Join("static", world), filepath.Join(stage, world)); err != nil {
				return err
			}
		}
	} else if err := copyTemplate(src, stage); err != nil {
		return err
	}

	// Never import another cluster's identity or player lists.
	keep := []string{"cluster_token.txt", "adminlist.txt", "blocklist.txt", "whitelist.txt"}
	if src == "" {
		keep = append(keep, "cluster.ini")
	}
	for _, name := range keep {
		dst := filepath.Join(stage, name)
		if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
			return err
		}
		data, err := os.ReadFile(filepath.Join(current, name))
		if os.IsNotExist(err) && name != "cluster.ini" {
			continue
		}
		if err != nil {
			return err
		}
		// The stock template always creates a linked Master and Caves.
		// Keep the current identity and network settings, but enable sharding.
		if name == "cluster.ini" {
			data = enableTemplateShards(data)
		}
		if err = os.WriteFile(dst, data, 0600); err != nil {
			return err
		}
	}
	return nil
}

// Do not round-trip cluster.ini through an INI writer. Room names and
// descriptions can contain literal '#' and ';' that look like comments.
func enableTemplateShards(data []byte) []byte {
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	const enabled = "shard_enabled = true"
	lines := strings.SplitAfter(string(data), "\n")
	header := -1
	inShard, found := false, false
	for i, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if strings.HasPrefix(trimmed, "[") {
			section, _, ok := strings.Cut(trimmed[1:], "]")
			inShard = ok && strings.TrimSpace(section) == "SHARD"
			if inShard {
				header = i
			}
			continue
		}
		if !inShard {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(key) == "shard_enabled" {
			suffix := ""
			if j := strings.IndexAny(value, "#;\r\n"); j >= 0 {
				suffix = value[len(strings.TrimRight(value[:j], " \t")):]
			}
			lines[i] = enabled + suffix
			found = true
		}
	}
	if !found {
		if header < 0 {
			lines = append(lines, eol+"[SHARD]"+eol+enabled+eol)
		} else {
			lines[header] = strings.TrimRight(lines[header], "\r\n") + eol + enabled + eol
		}
	}
	return []byte(strings.Join(lines, ""))
}

func (p *GameHandler) RegisterMaintenance(router *gin.RouterGroup, backups *backup.BackupService) {
	router.GET("/api/game/preinstall", func(c *gin.Context) {
		templates, err := installedTemplates()
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		names := make([]string, 0, len(templates))
		for name := range templates {
			names = append(names, name)
		}
		response.OkWithData(names, c)
	})
	router.POST("/api/game/preinstall", func(c *gin.Context) {
		var req struct{ Name string }
		if c.ShouldBindJSON(&req) != nil || req.Name == "" {
			response.FailWithMessage("请选择世界模板", c)
			return
		}
		templates, err := installedTemplates()
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		src, ok := templates[req.Name]
		if !ok {
			response.FailWithMessage("模板未安装或缺少 cluster.ini、Master/server.ini", c)
			return
		}
		cluster := context.GetClusterName(c)
		err = backups.ApplyTemplate(cluster, func(stage string) error { return prepareTemplate(src, p.archive.ClusterPath(cluster), stage) })
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithMessage("success", c)
	})
	router.POST("/api/game/clean/level", func(c *gin.Context) {
		generation := p.archive.ArchiveGeneration()
		var req struct {
			Level             string
			ArchiveGeneration *uint64 `json:"archiveGeneration"`
		}
		if c.ShouldBindJSON(&req) != nil || !isValidLevelName(req.Level) || strings.Contains(req.Level, "..") || req.Level == "." {
			response.FailWithMessage("无效的世界标识", c)
			return
		}
		cluster := context.GetClusterName(c)
		if err := p.archive.LockEdit(); err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		defer p.archive.ArchiveMu.Unlock()
		if generation != p.archive.ArchiveGeneration() || req.ArchiveGeneration != nil && *req.ArchiveGeneration != generation {
			response.FailWithMessage("存档已变更，请刷新后重新确认清除", c)
			return
		}
		if err := c.Request.Context().Err(); err != nil {
			return
		}
		if err := p.cleanLevel(c, cluster, req.Level); err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithMessage("success", c)
	})
}

func (p *GameHandler) cleanLevel(c *gin.Context, cluster, id string) error {
	if !filepath.IsLocal(cluster) || cluster == "." || strings.ContainsAny(cluster, "/\\:") {
		return errors.New("无效的集群目录")
	}
	root := p.archive.ClusterPath(cluster)
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("无效的集群目录")
	}
	// Cleaning must never invoke the default-world initializer.
	data, err := os.ReadFile(filepath.Join(root, "level.json"))
	if err != nil {
		return err
	}
	var config levelConfig.LevelConfig
	if err = json.Unmarshal(data, &config); err != nil {
		return err
	}
	found := false
	for _, item := range config.LevelList {
		if item.File == id {
			found = true
			break
		}
	}
	if !found {
		return errors.New("世界不在当前集群中")
	}
	dir := filepath.Join(root, id)
	info, err = os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || !regularFile(filepath.Join(dir, "server.ini")) {
		return errors.New("世界目录或 server.ini 无效")
	}
	running, err := p.process.Status(cluster, id)
	if err != nil {
		return err
	}
	if running {
		return errors.New("请先停止目标世界")
	}
	// Do not start a queued deletion after the requester has gone away.
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	for _, name := range []string{"save", "backup", "server_chat_log.txt", "server_log.txt"} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("清理 %s 失败: %w", name, err)
		}
	}
	return nil
}
