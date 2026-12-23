package player

import (
	"context"
	"dst-admin-go/internal/service/archive"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type playerListResult struct {
	players []PlayerInfo
	err     error
}

type playerListWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *playerListWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func playerListGate(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	ch := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(ch) }) }
	t.Cleanup(release)
	return ch, release
}

func waitPlayerListSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for query synchronization")
	}
}

func startPlayerList(p *PlayerService, ctx context.Context, cluster string, load func(context.Context) ([]PlayerInfo, error)) <-chan playerListResult {
	result := make(chan playerListResult, 1)
	go func() {
		players, err := p.mergePlayerAllList(ctx, cluster, load)
		result <- playerListResult{players: players, err: err}
	}()
	return result
}

func joinPlayerList(t *testing.T, p *PlayerService, ctx context.Context, cluster string) <-chan playerListResult {
	t.Helper()
	observed := &playerListWaitContext{Context: ctx, waiting: make(chan struct{})}
	result := startPlayerList(p, observed, cluster, func(context.Context) ([]PlayerInfo, error) {
		return nil, errors.New("waiter unexpectedly executed load")
	})
	waitPlayerListSignal(t, observed.waiting)
	return result
}

func receivePlayerList(t *testing.T, result <-chan playerListResult) playerListResult {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for query result")
		return playerListResult{}
	}
}

func assertNoPlayerListInFlight(t *testing.T, p *PlayerService) {
	t.Helper()
	p.allListMu.Lock()
	defer p.allListMu.Unlock()
	if len(p.allListInFlight) != 0 {
		t.Fatalf("unfinished queries: %d", len(p.allListInFlight))
	}
}

func TestPlayerAllListMergeAndSliceIsolation(t *testing.T) {
	p := NewPlayerService(&archive.PathResolver{})
	gate, release := playerListGate(t)
	started := make(chan struct{})
	var calls atomic.Int32
	source := []PlayerInfo{{KuId: "KU_1", Name: "original"}}
	leader := startPlayerList(p, context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
		calls.Add(1)
		close(started)
		<-gate
		return source, nil
	})
	waitPlayerListSignal(t, started)
	results := []<-chan playerListResult{leader}
	for i := 0; i < 16; i++ {
		results = append(results, joinPlayerList(t, p, context.Background(), "Cluster_1"))
	}
	release()
	for i, result := range results {
		got := receivePlayerList(t, result)
		if got.err != nil || !reflect.DeepEqual(got.players, source) {
			t.Fatalf("caller %d: got %+v, %v", i, got.players, got.err)
		}
		got.players[0].Name = fmt.Sprintf("caller-%d", i)
	}
	if source[0].Name != "original" || calls.Load() != 1 {
		t.Fatalf("source=%+v loads=%d", source, calls.Load())
	}
	assertNoPlayerListInFlight(t, p)
	fresh, err := p.mergePlayerAllList(context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
		calls.Add(1)
		return []PlayerInfo{{KuId: "KU_2"}}, nil
	})
	if err != nil || len(fresh) != 1 || fresh[0].KuId != "KU_2" || calls.Load() != 2 {
		t.Fatalf("completed result was reused: %+v, %v, loads=%d", fresh, err, calls.Load())
	}
	assertNoPlayerListInFlight(t, p)
}

func TestPlayerAllListClusterAndGenerationIsolation(t *testing.T) {
	paths := &archive.PathResolver{}
	p := NewPlayerService(paths)
	var calls atomic.Int32
	type query struct {
		result  <-chan playerListResult
		waiter  <-chan playerListResult
		release func()
		name    string
	}
	start := func(cluster, name string) query {
		gate, release := playerListGate(t)
		started := make(chan struct{})
		result := startPlayerList(p, context.Background(), cluster, func(context.Context) ([]PlayerInfo, error) {
			calls.Add(1)
			close(started)
			<-gate
			return []PlayerInfo{{Name: name}}, nil
		})
		waitPlayerListSignal(t, started)
		return query{result, joinPlayerList(t, p, context.Background(), cluster), release, name}
	}
	queries := []query{start("Cluster_1", "old"), start("Cluster_2", "other")}
	paths.ArchiveMu.Lock()
	finish := paths.BeginReplacement()
	finish(true)
	paths.ArchiveMu.Unlock()
	queries = append(queries, start("Cluster_1", "new"))
	for _, q := range queries {
		q.release()
		for _, result := range []<-chan playerListResult{q.result, q.waiter} {
			got := receivePlayerList(t, result)
			if got.err != nil || len(got.players) != 1 || got.players[0].Name != q.name {
				t.Fatalf("query %s mixed with another key: %+v, %v", q.name, got.players, got.err)
			}
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("loads=%d, want 3", calls.Load())
	}
	assertNoPlayerListInFlight(t, p)
}

func TestPlayerAllListWaiterCancellation(t *testing.T) {
	p := NewPlayerService(&archive.PathResolver{})
	gate, release := playerListGate(t)
	started := make(chan struct{})
	leader := startPlayerList(p, context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
		close(started)
		<-gate
		return []PlayerInfo{{Name: "fresh"}}, nil
	})
	waitPlayerListSignal(t, started)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiter := joinPlayerList(t, p, ctx, "Cluster_1")
	survivor := joinPlayerList(t, p, context.Background(), "Cluster_1")
	cancel()
	if got := receivePlayerList(t, waiter); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("waiter error=%v", got.err)
	}
	select {
	case got := <-leader:
		t.Fatalf("waiter cancellation stopped leader: %+v", got)
	default:
	}
	release()
	for _, result := range []<-chan playerListResult{leader, survivor} {
		got := receivePlayerList(t, result)
		if got.err != nil || len(got.players) != 1 || got.players[0].Name != "fresh" {
			t.Fatalf("surviving caller: %+v, %v", got.players, got.err)
		}
	}
	assertNoPlayerListInFlight(t, p)
}

func TestPlayerAllListLeaderCancellationIsShared(t *testing.T) {
	p := NewPlayerService(&archive.PathResolver{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	leader := startPlayerList(p, ctx, "Cluster_1", func(loadCtx context.Context) ([]PlayerInfo, error) {
		close(started)
		if loadCtx != ctx {
			return nil, errors.New("load did not receive leader context")
		}
		<-loadCtx.Done()
		return nil, loadCtx.Err()
	})
	waitPlayerListSignal(t, started)
	waiter := joinPlayerList(t, p, context.Background(), "Cluster_1")
	cancel()
	for _, result := range []<-chan playerListResult{leader, waiter} {
		if got := receivePlayerList(t, result); !errors.Is(got.err, context.Canceled) {
			t.Fatalf("shared cancellation error=%v", got.err)
		}
	}
	assertNoPlayerListInFlight(t, p)
	_, err := p.mergePlayerAllList(context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatalf("retry after cancellation: %v", err)
	}
}

func TestPlayerAllListPreCanceledContext(t *testing.T) {
	p := NewPlayerService(&archive.PathResolver{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := p.mergePlayerAllList(ctx, "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
		t.Fatal("pre-canceled request executed load")
		return nil, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	assertNoPlayerListInFlight(t, p)
}

func TestPlayerAllListFailuresAreSharedAndRetried(t *testing.T) {
	for _, failure := range []string{"error", "panic", "goexit"} {
		t.Run(failure, func(t *testing.T) {
			p := NewPlayerService(&archive.PathResolver{})
			gate, release := playerListGate(t)
			started := make(chan struct{})
			leaderExited := make(chan struct{})
			wantErr := errors.New("load failed")
			leader := startPlayerList(p, context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
				defer close(leaderExited)
				close(started)
				<-gate
				switch failure {
				case "panic":
					panic("broken load")
				case "goexit":
					runtime.Goexit()
				}
				return []PlayerInfo{{Name: "partial"}}, wantErr
			})
			waitPlayerListSignal(t, started)
			waiter := joinPlayerList(t, p, context.Background(), "Cluster_1")
			release()
			got := receivePlayerList(t, waiter)
			if got.err == nil {
				t.Fatal("waiter did not receive failure")
			}
			if failure == "error" && (!errors.Is(got.err, wantErr) || len(got.players) != 1 || got.players[0].Name != "partial") {
				t.Fatalf("partial failure not preserved: %+v, %v", got.players, got.err)
			}
			if failure == "panic" && !strings.Contains(got.err.Error(), "broken load") {
				t.Fatalf("panic not reported: %v", got.err)
			}
			if failure != "goexit" {
				first := receivePlayerList(t, leader)
				if first.err != got.err || !reflect.DeepEqual(first.players, got.players) {
					t.Fatalf("leader/waiter failures differ: %+v, %+v", first, got)
				}
			}
			waitPlayerListSignal(t, leaderExited)
			assertNoPlayerListInFlight(t, p)
			players, err := p.mergePlayerAllList(context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
				return []PlayerInfo{{Name: "retry"}}, nil
			})
			if err != nil || len(players) != 1 || players[0].Name != "retry" {
				t.Fatalf("retry failed: %+v, %v", players, err)
			}
			assertNoPlayerListInFlight(t, p)
		})
	}
}

func TestPlayerAllListPreservesNilAndEmptySlices(t *testing.T) {
	p := NewPlayerService(&archive.PathResolver{})
	for _, want := range [][]PlayerInfo{nil, {}} {
		got, err := p.mergePlayerAllList(context.Background(), "Cluster_1", func(context.Context) ([]PlayerInfo, error) {
			return want, nil
		})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, %v; want %#v", got, err, want)
		}
	}
}
