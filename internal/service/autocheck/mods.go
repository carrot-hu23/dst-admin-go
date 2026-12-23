package autocheck

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yuin/gopher-lua/ast"
	"github.com/yuin/gopher-lua/parse"
)

// Inspect the table syntax only. Do not execute modoverrides.lua or count
// disabled mods, comments or nested configuration options as subscriptions.
func enabledMods(path string) (map[string]bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	chunk, err := parse.Parse(f, path)
	if err != nil {
		return nil, err
	}
	enabled := make(map[string]bool)
	if len(chunk) != 1 {
		return enabled, nil
	}
	ret, ok := chunk[0].(*ast.ReturnStmt)
	if !ok || len(ret.Exprs) != 1 {
		return enabled, nil
	}
	table, ok := ret.Exprs[0].(*ast.TableExpr)
	if !ok {
		return enabled, nil
	}
	for _, field := range table.Fields {
		name, ok := field.Key.(*ast.StringExpr)
		if !ok || !strings.HasPrefix(name.Value, "workshop-") {
			continue
		}
		id := strings.TrimPrefix(name.Value, "workshop-")
		if _, err := strconv.ParseUint(id, 10, 64); err != nil {
			continue
		}
		delete(enabled, id)
		options, ok := field.Value.(*ast.TableExpr)
		if !ok {
			continue
		}
		for _, option := range options.Fields {
			key, ok := option.Key.(*ast.StringExpr)
			if ok && key.Value == "enabled" {
				_, enabled[id] = option.Value.(*ast.TrueExpr)
			}
		}
	}
	return enabled, nil
}

// Only WorkshopItemsInstalled describes the installed revision. Other ACF
// sections can contain a newer timestamp before a download has completed.
func installedMods(root string, enabled map[string]bool) (map[string]int64, error) {
	f, err := os.Open(filepath.Join(root, "appworkshop_322330.acf"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	items := make(map[string]int64)
	scanner := bufio.NewScanner(f)
	depth := -1
	var id string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if depth < 0 {
			if line == `"WorkshopItemsInstalled"` {
				depth = 0
			}
			continue
		}
		switch line {
		case "{":
			depth++
		case "}":
			depth--
			if depth == 0 {
				return items, nil
			}
			if depth == 1 {
				id = ""
			}
		default:
			if depth == 1 {
				id = strings.Trim(line, `"`)
			}
			if depth != 2 || !enabled[id] {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) != 2 || fields[0] != `"timeupdated"` {
				continue
			}
			stamp, err := strconv.ParseInt(strings.Trim(fields[1], `"`), 10, 64)
			if err != nil || stamp <= 0 {
				continue
			}
			info, err := os.Stat(filepath.Join(root, "content", "322330", id))
			if err == nil && info.IsDir() {
				items[id] = stamp
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("未读取到完整的模组安装清单")
}

func (s *Service) modRevision(ctx context.Context, cluster, level, wanted string) (string, error) {
	enabled, err := enabledMods(s.paths.ModoverridesPath(cluster, level))
	if err != nil || len(enabled) == 0 {
		return "", err
	}
	root, err := s.paths.UgcWorkshopRoot(cluster, level)
	if err != nil {
		return "", err
	}
	installed, err := installedMods(root, enabled)
	if os.IsNotExist(err) && wanted != "" {
		installed = make(map[string]int64)
	} else if err != nil {
		return "", err
	}
	// Missing entries only justify a retry if this worker already observed
	// a newer Steam revision for that installed mod.
	for _, entry := range strings.Split(wanted, ",") {
		id, _, ok := strings.Cut(entry, ":")
		if _, found := installed[id]; ok && enabled[id] && !found {
			installed[id] = 0
		}
	}
	ids := make([]string, 0, len(installed))
	for id := range installed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var newer []string
	for len(ids) > 0 {
		n := min(len(ids), 100)
		data := url.Values{"itemcount": {strconv.Itoa(n)}}
		for i, id := range ids[:n] {
			data.Set(fmt.Sprintf("publishedfileids[%d]", i), id)
		}
		batch, err := newerMods(ctx, data, installed)
		if err != nil {
			return "", err
		}
		newer = append(newer, batch...)
		ids = ids[n:]
	}
	sort.Strings(newer)
	return strings.Join(newer, ","), nil
}

func newerMods(ctx context.Context, data url.Values, installed map[string]int64) ([]string, error) {
	const endpoint = "https://api.steampowered.com/ISteamRemoteStorage/GetPublishedFileDetails/v1/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Steam: %s", resp.Status)
	}
	var payload struct {
		Response struct {
			Result int `json:"result"`
			Items  []struct {
				Result  int    `json:"result"`
				ID      string `json:"publishedfileid"`
				Updated int64  `json:"time_updated"`
			} `json:"publishedfiledetails"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Response.Result != 1 {
		return nil, errors.New("Steam 模组查询失败")
	}
	var newer []string
	for _, item := range payload.Response.Items {
		if local, ok := installed[item.ID]; ok && item.Result == 1 && item.Updated > local {
			newer = append(newer, fmt.Sprintf("%s:%d", item.ID, item.Updated))
		}
	}
	return newer, nil
}

// Check the installed ACF timestamps independently of Steam's response. A
// missing local entry must not count as a successful download.
func (s *Service) modsInstalled(cluster, level, wanted string) (bool, error) {
	enabled, err := enabledMods(s.paths.ModoverridesPath(cluster, level))
	if err != nil {
		return false, err
	}
	root, err := s.paths.UgcWorkshopRoot(cluster, level)
	if err != nil {
		return false, err
	}
	installed, err := installedMods(root, enabled)
	if os.IsNotExist(err) {
		installed = nil
	} else if err != nil {
		return false, err
	}
	for _, entry := range strings.Split(wanted, ",") {
		id, stamp, _ := strings.Cut(entry, ":")
		expected, err := strconv.ParseInt(stamp, 10, 64)
		if err != nil {
			return false, err
		}
		if enabled[id] && installed[id] < expected {
			return false, nil
		}
	}
	return true, nil
}
