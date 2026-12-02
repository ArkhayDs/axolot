package api

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/arkhayds/axolot/internal/mcp"
	"github.com/arkhayds/axolot/internal/store"
)

// mcpRetryDelay leaves a server that failed to open out of the chat, so each question does not wait on it again.
const mcpRetryDelay = 2 * time.Minute

// mcpPool keeps one MCP session per server id, opened by the first chat turn needing it and kept between questions.
type mcpPool struct {
	open    func(context.Context, store.McpServer) openedMcp
	mu      sync.Mutex
	entries map[int64]*pooledMcp
	// dropped are the sessions waiting for closeLater, closed sooner by closeAll.
	dropped map[*mcp.Session]*time.Timer
}

// pooledMcp is one server's open session, or its last failure until retryAt; mu makes concurrent turns share one opening.
// off keeps a disabled or deleted server closed to the answers still running.
type pooledMcp struct {
	mu sync.Mutex
	openedMcp
	retryAt time.Time
	off     bool
}

// errMcpOff answers the calls of a running answer to a server the user has just disabled or deleted.
var errMcpOff = errors.New("server turned off in the MCP panel")

// openedMcp is one server's session and tools, or why it could not be opened.
type openedMcp struct {
	session *mcp.Session
	tools   []mcp.Tool
	err     error
}

// entry returns the server's slot, empty on first use.
func (p *mcpPool) entry(id int64) *pooledMcp {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries == nil {
		p.entries = map[int64]*pooledMcp{}
	}
	e, ok := p.entries[id]
	if !ok {
		e = &pooledMcp{}
		p.entries[id] = e
	}
	return e
}

// session returns the server's session and tools, opening them when none is open and no failure is recent.
// @param lost - session a call just found unknown to the server, replaced unless another turn already did; nil for none
func (p *mcpPool) session(ctx context.Context, m store.McpServer, lost *mcp.Session) openedMcp {
	e := p.entry(m.ID)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.off {
		return openedMcp{err: errMcpOff}
	}
	if (e.session != nil && e.session != lost && !e.session.Gone()) || (e.err != nil && time.Now().Before(e.retryAt)) {
		return e.openedMcp
	}
	return p.replace(ctx, e, p.open(ctx, m))
}

// relist asks the server's session for its tools again, so a turn or the panel sees what the server offers now;
// a session gone or unknown to the server is reopened.
// @param retry - try now even after a recent failure, as the panel does; a chat turn waits for retryAt
func (p *mcpPool) relist(ctx context.Context, m store.McpServer, retry bool) openedMcp {
	e := p.entry(m.ID)
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.off:
		return openedMcp{err: errMcpOff}
	case e.err != nil && !retry && time.Now().Before(e.retryAt):
		return e.openedMcp
	case e.session != nil && !e.session.Gone():
		listCtx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
		tools, err := e.session.Tools(listCtx)
		cancel()
		if err == nil {
			e.tools = tools
			return e.openedMcp
		}
		if !mcp.Lost(err) {
			return p.replace(ctx, e, openedMcp{err: err})
		}
	}
	return p.replace(ctx, e, p.open(ctx, m))
}

// replace drops the entry's session for an opening's outcome; a failure caused by ctx ending is not kept,
// the server did nothing wrong. The caller holds e.mu.
func (p *mcpPool) replace(ctx context.Context, e *pooledMcp, opened openedMcp) openedMcp {
	p.closeLater(e.session)
	switch {
	case opened.err == nil:
		e.openedMcp, e.retryAt = opened, time.Time{}
	case ctx.Err() == nil:
		e.openedMcp, e.retryAt = opened, time.Now().Add(mcpRetryDelay)
	default:
		e.openedMcp = openedMcp{}
	}
	return opened
}

// forget drops a server's session or failure, so the next turn opens it with its saved settings and current tools.
// The entry stays: a turn opening it meanwhile stores its session there, where a later forget still finds it.
// @param off - server disabled or deleted: answers still running get errMcpOff instead of reopening it
func (p *mcpPool) forget(id int64, off bool) {
	e := p.entry(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	p.closeLater(e.session)
	e.openedMcp, e.retryAt, e.off = openedMcp{}, time.Time{}, off
}

// closeAll ends every session at once as Axolot stops, dropped ones included, giving up when ctx ends.
func (p *mcpPool) closeAll(ctx context.Context) {
	p.mu.Lock()
	entries := slices.Collect(maps.Values(p.entries))
	dropped := slices.Collect(maps.Keys(p.dropped))
	for _, timer := range p.dropped {
		timer.Stop()
	}
	p.dropped = nil
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, session := range dropped {
		wg.Go(func() { session.Close() })
	}
	for _, e := range entries {
		wg.Go(func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.session != nil {
				e.session.Close()
			}
			e.openedMcp, e.retryAt = openedMcp{}, time.Time{}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		slog.Warn("mcp sessions still closing at shutdown", "err", ctx.Err())
	}
}

// closeLater closes a dropped session once the calls still running on it can have ended.
func (p *mcpPool) closeLater(session *mcp.Session) {
	if session == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dropped == nil {
		p.dropped = map[*mcp.Session]*time.Timer{}
	}
	p.dropped[session] = time.AfterFunc(toolTimeout, func() {
		p.mu.Lock()
		delete(p.dropped, session)
		p.mu.Unlock()
		session.Close()
	})
}

// call runs a server's tool; a call that never reached the tool reopens the session and runs once more.
// @param arguments - JSON object written by the model
func (p *mcpPool) call(ctx context.Context, m store.McpServer, tool, arguments string) (string, error) {
	opened := p.session(ctx, m, nil)
	if opened.err != nil {
		return "", opened.err
	}
	text, err := opened.session.Call(ctx, tool, arguments)
	if !mcp.Lost(err) {
		return text, err
	}
	slog.Info("mcp session lost, reopening", "server", m.Name, "err", err)
	if opened = p.session(ctx, m, opened.session); opened.err != nil {
		return "", opened.err
	}
	return opened.session.Call(ctx, tool, arguments)
}

// openMcp connects to one server and lists its tools within the probe timeout; the session outlives that timeout.
func (s *Server) openMcp(ctx context.Context, m store.McpServer) openedMcp {
	token, err := s.mcpToken(ctx, m)
	if err != nil {
		return openedMcp{err: err}
	}
	ctx, cancel := context.WithTimeout(ctx, mcpProbeTimeout)
	defer cancel()
	session, err := mcp.Open(ctx, m.URL, token)
	if err != nil {
		return openedMcp{err: err}
	}
	tools, err := session.Tools(ctx)
	if err != nil {
		session.Close()
		return openedMcp{err: err}
	}
	return openedMcp{session: session, tools: tools}
}
