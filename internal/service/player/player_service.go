package player

import (
	"context"
	"dst-admin-go/internal/service/archive"
	"dst-admin-go/internal/service/game"
	"dst-admin-go/internal/service/levelConfig"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type PlayerInfo struct {
	Key       string `json:"key"`
	Day       string `json:"day"`
	KuId      string `json:"kuId"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	LevelName string `json:"levelName"`
}

type playerListKey struct {
	cluster    string
	generation uint64
}

type playerListCall struct {
	done    chan struct{}
	players []PlayerInfo
	err     error
}

type PlayerService struct {
	archive         *archive.PathResolver
	sequence        atomic.Uint64
	allListMu       sync.Mutex
	allListInFlight map[playerListKey]*playerListCall
}

func NewPlayerService(paths *archive.PathResolver) *PlayerService {
	return &PlayerService{archive: paths}
}

var ErrOffline = errors.New("世界未运行")

func (p *PlayerService) GetPlayerList(ctx context.Context, cluster, level string, process game.Process) ([]PlayerInfo, error) {
	up, err := process.Status(cluster, level)
	if err != nil {
		return nil, err
	}
	if !up {
		return nil, ErrOffline
	}
	return p.query(ctx, cluster, level, process)
}

// Read only output appended after this request. An explicit count distinguishes
// an empty world from a console error, log rotation or incomplete output.
func (p *PlayerService) query(ctx context.Context, cluster, level string, process game.Process) ([]PlayerInfo, error) {
	const command = "for i,v in ipairs(AllPlayers) do print(k..i..'|'..math.floor(v.components.age:GetAgeInDays())..'|'..v.userid..'|'..v.prefab..'|'..(v.name or ''):gsub('%c',' ')) end print(k..'end|'..#AllPlayers)"
	players := []PlayerInfo{}
	err := p.readReplies(ctx, cluster, level, process, command, func(result string) (bool, error) {
		if n, ok := strings.CutPrefix(result, "end|"); ok {
			count, err := strconv.Atoi(strings.TrimSpace(n))
			if err != nil || count != len(players) {
				return false, errors.New("玩家列表不完整")
			}
			return true, nil
		}
		fields := strings.SplitN(result, "|", 5)
		if len(fields) != 5 || fields[0] != strconv.Itoa(len(players)+1) || fields[2] == "" {
			return false, errors.New("玩家信息解析失败")
		}
		players = append(players, PlayerInfo{Key: fields[0], Day: fields[1], KuId: fields[2], Role: fields[3], Name: fields[4], LevelName: level})
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return players, nil
}

// Open the log before sending once. Wait for matching new lines until the
// final reply, a parsing error, client cancellation, or the five-second limit.
func (p *PlayerService) readReplies(ctx context.Context, cluster, level string, process game.Process, command string, accept func(string) (bool, error)) error {
	f, err := os.Open(p.archive.ServerLogPath(cluster, level))
	if err != nil {
		return fmt.Errorf("读取玩家日志失败: %w", err)
	}
	defer f.Close()
	if _, err = f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	marker := fmt.Sprintf("panel%d:", p.sequence.Add(1))
	if err := ctx.Err(); err != nil {
		return err
	}
	command = "local k='" + marker + "' " + command
	if err = process.Command(cluster, level, command); err != nil {
		return fmt.Errorf("发送玩家指令失败: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	var tail string
	buf := make([]byte, 32*1024)
	for {
		if ctx.Err() != nil {
			return fmt.Errorf("未收到完整的游戏回执: %w", ctx.Err())
		}
		n, err := f.Read(buf)
		if err != nil && err != io.EOF {
			return err
		}
		if n == 0 {
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
			continue
		}
		tail += string(buf[:n])
		for {
			line, rest, ok := strings.Cut(tail, "\n")
			if !ok {
				break
			}
			tail = rest
			_, result, ok := strings.Cut(strings.TrimSuffix(line, "\r"), marker)
			if !ok || strings.HasPrefix(result, "'") {
				continue
			} // echoed command
			done, err := accept(result)
			if done || err != nil {
				return err
			}
		}
		if len(tail) > 1<<20 {
			return errors.New("玩家日志行过长")
		}
	}
}

// Query each running shard's AllPlayers so every action can target the
// owning world. The master client table has no stable shard-local index.
func (p *PlayerService) GetPlayerAllList(ctx context.Context, cluster string, process game.Process) ([]PlayerInfo, error) {
	return p.mergePlayerAllList(ctx, cluster, func(ctx context.Context) ([]PlayerInfo, error) {
		return p.loadPlayerAllList(ctx, cluster, process)
	})
}

func (p *PlayerService) mergePlayerAllList(ctx context.Context, cluster string, load func(context.Context) ([]PlayerInfo, error)) ([]PlayerInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := playerListKey{cluster: cluster, generation: p.archive.ArchiveGeneration()}
	p.allListMu.Lock()
	call, waiting := p.allListInFlight[key]
	if !waiting {
		if p.allListInFlight == nil {
			p.allListInFlight = make(map[playerListKey]*playerListCall)
		}
		call = &playerListCall{done: make(chan struct{}), err: errors.New("玩家列表查询异常终止")}
		p.allListInFlight[key] = call
	}
	p.allListMu.Unlock()

	if waiting {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
		}
	} else {
		func() {
			defer func() {
				if r := recover(); r != nil {
					call.err = fmt.Errorf("玩家列表查询异常: %v", r)
				}
				p.allListMu.Lock()
				delete(p.allListInFlight, key)
				close(call.done)
				p.allListMu.Unlock()
			}()
			call.players, call.err = load(ctx)
		}()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var players []PlayerInfo
	if call.players != nil {
		players = make([]PlayerInfo, len(call.players))
		copy(players, call.players)
	}
	return players, call.err
}

func (p *PlayerService) loadPlayerAllList(ctx context.Context, cluster string, process game.Process) ([]PlayerInfo, error) {
	var worlds []string
	if runtime.GOOS == "linux" {
		active, err := game.LinuxWorldProcesses(cluster)
		if err != nil {
			return nil, err
		}
		for name := range active {
			worlds = append(worlds, name)
		}
	} else {
		cfg, err := func() (*levelConfig.LevelConfig, error) {
			p.archive.ArchiveMu.Lock()
			defer p.archive.ArchiveMu.Unlock()
			return levelConfig.NewLevelConfigUtils(p.archive).GetLevelConfig(cluster)
		}()
		if err != nil {
			return nil, err
		}
		for _, world := range cfg.LevelList {
			up, err := process.Status(cluster, world.File)
			if err != nil {
				return nil, err
			}
			if up {
				worlds = append(worlds, world.File)
			}
		}
	}
	if len(worlds) == 0 {
		return nil, ErrOffline
	}
	sort.Strings(worlds)
	results := make([][]PlayerInfo, len(worlds))
	failures := make([]error, len(worlds))
	var wg sync.WaitGroup
	for i, world := range worlds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					failures[i] = fmt.Errorf("%s: 查询异常 %v", world, r)
				}
			}()
			list, err := p.query(ctx, cluster, world, process)
			if err != nil {
				failures[i] = fmt.Errorf("%s: %w", world, err)
				return
			}
			results[i] = list
		}()
	}
	wg.Wait()
	players := []PlayerInfo{}
	seen := map[string]bool{}
	for _, items := range results {
		for _, player := range items {
			if seen[player.KuId] {
				return nil, errors.New("玩家正在切换世界，请重新查询")
			}
			seen[player.KuId] = true
			players = append(players, player)
		}
	}
	return players, errors.Join(failures...)
}
