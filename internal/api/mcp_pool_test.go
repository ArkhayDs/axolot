package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/arkhayds/axolot/internal/mcp"
	"github.com/arkhayds/axolot/internal/store"
)

// countOpens makes the server's pool count its real openings.
func countOpens(s *Server) *atomic.Int32 {
	opens := &atomic.Int32{}
	s.mcpSessions.open = func(ctx context.Context, m store.McpServer) openedMcp {
		opens.Add(1)
		return s.openMcp(ctx, m)
	}
	return opens
}

// restartable is an MCP server whose restart swaps the handler behind its address.
func restartable(t *testing.T) (ts *httptest.Server, restart func()) {
	t.Helper()
	var serve atomic.Value
	serve.Store(mcpHandlerWithToken())
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serve.Load().(http.HandlerFunc)(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, func() { serve.Store(mcpHandlerWithToken()) }
}

func TestPoolSharesOneSessionBetweenTurns(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}

	sessions := make(chan *mcp.Session, 3)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { sessions <- s.mcpSessions.session(context.Background(), m, nil).session })
	}
	wg.Wait()
	close(sessions)
	first := <-sessions
	for session := range sessions {
		if session != first {
			t.Fatal("turns got different sessions")
		}
	}
	if first == nil || opens.Load() != 1 {
		t.Fatalf("session=%v opens=%d", first, opens.Load())
	}
}

func TestPoolLeavesAFailedServerOutForAWhile(t *testing.T) {
	opens := 0
	p := &mcpPool{open: func(context.Context, store.McpServer) openedMcp {
		opens++
		return openedMcp{err: errors.New("down")}
	}}
	m := store.McpServer{ID: 1}

	p.session(context.Background(), m, nil)
	if o := p.session(context.Background(), m, nil); o.err == nil || opens != 1 {
		t.Fatalf("err=%v opens=%d", o.err, opens)
	}
	p.entries[1].retryAt = time.Now()
	if p.session(context.Background(), m, nil); opens != 2 {
		t.Fatalf("not retried after the delay, opens=%d", opens)
	}
}

func TestPoolRetriesAnOpeningCutByTheTurnEnding(t *testing.T) {
	opens := 0
	p := &mcpPool{open: func(ctx context.Context, _ store.McpServer) openedMcp {
		opens++
		return openedMcp{err: ctx.Err()}
	}}
	m := store.McpServer{ID: 1}
	ended, cancel := context.WithCancel(context.Background())
	cancel()

	p.session(ended, m, nil)
	if p.session(context.Background(), m, nil); opens != 2 {
		t.Fatalf("server left out after a turn ended, opens=%d", opens)
	}
}

func TestPoolReopensALostSessionAndCallsOnceMore(t *testing.T) {
	ts, restart := restartable(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	if _, err := s.mcpSessions.call(context.Background(), m, "get_kpis", `{}`); err != nil {
		t.Fatal(err)
	}

	restart()
	got, err := s.mcpSessions.call(context.Background(), m, "get_kpis", `{}`)
	if err != nil || got != "kpis" || opens.Load() != 2 {
		t.Fatalf("got %q, err %v, opens=%d", got, err, opens.Load())
	}
}

func TestPoolReplacesAnEndedSession(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	first := s.mcpSessions.session(context.Background(), m, nil).session
	first.Close()
	for !first.Gone() {
		time.Sleep(time.Millisecond)
	}

	if again := s.mcpSessions.session(context.Background(), m, nil).session; again == first || opens.Load() != 2 {
		t.Fatalf("ended session kept, opens=%d", opens.Load())
	}
}

func TestPoolRelistKeepsALiveSession(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	first := s.mcpSessions.session(context.Background(), m, nil).session

	if o := s.mcpSessions.relist(context.Background(), m, false); o.session != first || len(o.tools) != 1 || opens.Load() != 1 {
		t.Fatalf("session kept=%v tools=%d opens=%d", o.session == first, len(o.tools), opens.Load())
	}
}

func TestPoolRelistReopensARestartedServer(t *testing.T) {
	ts, restart := restartable(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	s.mcpSessions.session(context.Background(), m, nil)

	restart()
	if o := s.mcpSessions.relist(context.Background(), m, false); o.err != nil || len(o.tools) != 1 || opens.Load() != 2 {
		t.Fatalf("err=%v tools=%d opens=%d", o.err, len(o.tools), opens.Load())
	}
}

func TestPoolRelistRetriesARecentFailureOnlyForThePanel(t *testing.T) {
	opens := 0
	p := &mcpPool{open: func(context.Context, store.McpServer) openedMcp {
		opens++
		return openedMcp{err: errors.New("down")}
	}}
	m := store.McpServer{ID: 1}
	p.session(context.Background(), m, nil)

	if p.relist(context.Background(), m, false); opens != 1 {
		t.Fatalf("chat turn retried a recent failure, opens=%d", opens)
	}
	if p.relist(context.Background(), m, true); opens != 2 {
		t.Fatalf("panel did not retry, opens=%d", opens)
	}
}

func TestPoolDoesNotRetryACallThatReachedTheServer(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}

	if _, err := s.mcpSessions.call(context.Background(), m, "missing", `{}`); err == nil || opens.Load() != 1 {
		t.Fatalf("err=%v opens=%d", err, opens.Load())
	}
}

func TestPoolReopensAForgottenServer(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	first := s.mcpSessions.session(context.Background(), m, nil).session

	s.mcpSessions.forget(m.ID, false)
	if again := s.mcpSessions.session(context.Background(), m, nil).session; again == nil || again == first || opens.Load() != 2 {
		t.Fatalf("session=%v opens=%d", again, opens.Load())
	}
}

func TestPoolRetriesAForgottenFailureAtOnce(t *testing.T) {
	opens := 0
	p := &mcpPool{open: func(context.Context, store.McpServer) openedMcp {
		opens++
		return openedMcp{err: errors.New("down")}
	}}
	m := store.McpServer{ID: 1}
	p.session(context.Background(), m, nil)

	p.forget(m.ID, false)
	p.forget(2, false)
	if p.session(context.Background(), m, nil); opens != 2 {
		t.Fatalf("not retried after forget, opens=%d", opens)
	}
}

func TestPoolKeepsATurnedOffServerClosed(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	s.mcpSessions.session(context.Background(), m, nil)

	s.mcpSessions.forget(m.ID, true)
	if _, err := s.mcpSessions.call(context.Background(), m, "get_kpis", `{}`); !errors.Is(err, errMcpOff) || opens.Load() != 1 {
		t.Fatalf("err=%v opens=%d", err, opens.Load())
	}
	s.mcpSessions.forget(m.ID, false)
	if o := s.mcpSessions.session(context.Background(), m, nil); o.err != nil || opens.Load() != 2 {
		t.Fatalf("not reopened once on again, err=%v opens=%d", o.err, opens.Load())
	}
}

func TestPoolCloseEndsEverySession(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	a := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	b := store.McpServer{ID: 2, Name: "autre", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	sessions := []*mcp.Session{
		s.mcpSessions.session(context.Background(), a, nil).session,
		s.mcpSessions.session(context.Background(), b, nil).session,
	}

	s.mcpSessions.closeAll(context.Background())
	for _, session := range sessions {
		if !session.Gone() {
			t.Fatal("session still open")
		}
	}
	if s.mcpSessions.session(context.Background(), a, nil); opens.Load() != 3 {
		t.Fatalf("closed session kept in the pool, opens=%d", opens.Load())
	}
}

func TestPoolCloseEndsDroppedSessions(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	dropped := s.mcpSessions.session(context.Background(), m, nil).session
	s.mcpSessions.forget(m.ID, false)

	s.mcpSessions.closeAll(context.Background())
	for !dropped.Gone() {
		time.Sleep(time.Millisecond)
	}
}

func TestPoolCloseGivesUpWhenStopTimeEnds(t *testing.T) {
	p := &mcpPool{}
	stuck := p.entry(1)
	stuck.mu.Lock()
	defer stuck.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p.closeAll(ctx)
}

func TestPoolLeavesAStoppedServerOut(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	opens := countOpens(s)
	m := store.McpServer{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}
	if _, err := s.mcpSessions.call(context.Background(), m, "get_kpis", `{}`); err != nil {
		t.Fatal(err)
	}

	ts.Close()
	if _, err := s.mcpSessions.call(context.Background(), m, "get_kpis", `{}`); err == nil {
		t.Fatal("call to a stopped server succeeded")
	}
	if o := s.mcpSessions.session(context.Background(), m, nil); o.err == nil || opens.Load() != 2 {
		t.Fatalf("err=%v opens=%d", o.err, opens.Load())
	}
}
