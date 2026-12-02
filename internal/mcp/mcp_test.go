package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/arkhayds/axolot/internal/mcp/mcptest"
)

// newServer serves newHandler, closed with the test.
func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(newHandler())
	t.Cleanup(ts.Close)
	return ts
}

// newHandler serves get_kpis, read-only, which echoes its arguments, broken, which always fails, and mute, which fails with no text;
// it answers 401 to requests without the bearer token "secret". Each handler knows only its own sessions.
func newHandler() http.HandlerFunc {
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{
		Name:        "get_kpis",
		Description: "KPIs of a scope",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: json.RawMessage(`{"type":"object","properties":{"scope":{"type":"string"}}}`),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "kpis for " + string(req.Params.Arguments)}}}, nil
	})
	server.AddTool(&sdk.Tool{Name: "broken", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "scope unknown"}}}, nil
		})
	server.AddTool(&sdk.Tool{Name: "mute", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{}}, nil
		})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}
}

func TestListToolsWithTheBearerToken(t *testing.T) {
	ts := newServer(t)
	tools, err := ListTools(context.Background(), ts.URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	if !slices.Equal(names, []string{"broken", "get_kpis", "mute"}) {
		t.Fatalf("names=%v", names)
	}
}

// openSession opens a session on newServer, closed with the test.
func openSession(t *testing.T) *Session {
	t.Helper()
	session, err := Open(context.Background(), newServer(t).URL, "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestToolsCarryTheirSchemaAndReadOnlyHint(t *testing.T) {
	tools, err := openSession(t).Tools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(tools, func(tool Tool) bool { return tool.Name == "get_kpis" })
	if i < 0 || tools[i].Description != "KPIs of a scope" || !strings.Contains(string(tools[i].Parameters), `"scope"`) || !tools[i].ReadOnly {
		t.Fatalf("tools=%+v", tools)
	}
	if j := slices.IndexFunc(tools, func(tool Tool) bool { return tool.Name == "broken" }); tools[j].ReadOnly {
		t.Fatalf("broken declares no hint: %+v", tools[j])
	}
}

func TestCallReturnsTheToolText(t *testing.T) {
	session := openSession(t)
	for arguments, want := range map[string]string{
		`{"scope":"store-12"}`: `kpis for {"scope":"store-12"}`,
		"":                     "kpis for {}",
		"null":                 "kpis for {}",
	} {
		text, err := session.Call(context.Background(), "get_kpis", arguments)
		if err != nil || text != want {
			t.Errorf("arguments %q: text=%q err=%v", arguments, text, err)
		}
	}
}

func TestCallReportsFailures(t *testing.T) {
	session := openSession(t)
	for name, tc := range map[string]struct{ tool, arguments, want string }{
		"tool failure":    {"broken", "", "scope unknown"},
		"silent failure":  {"mute", "", "without saying why"},
		"invalid JSON":    {"get_kpis", `{"scope":`, "not a JSON object"},
		"not an object":   {"get_kpis", `["store-12"]`, "not a JSON object"},
		"unknown to them": {"missing", "", "missing"},
	} {
		if _, err := session.Call(context.Background(), tc.tool, tc.arguments); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

// TestLostTellsWhenTheCallNeverReachedTheTool swaps the handler behind one address to restart or lock the server.
func TestLostTellsWhenTheCallNeverReachedTheTool(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(ts *httptest.Server, serve *atomic.Value)
		tool   string
		again  bool // checks a second call, made once the session is known dead
		lost   bool
	}{
		"server restarted":     {func(_ *httptest.Server, serve *atomic.Value) { serve.Store(newHandler()) }, "get_kpis", false, true},
		"session already dead": {func(_ *httptest.Server, serve *atomic.Value) { serve.Store(newHandler()) }, "get_kpis", true, true},
		"server stopped":       {func(ts *httptest.Server, _ *atomic.Value) { ts.Close() }, "get_kpis", false, true},
		"token refused": {func(_ *httptest.Server, serve *atomic.Value) {
			serve.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
		}, "get_kpis", false, true},
		"connection cut mid-call": {func(_ *httptest.Server, serve *atomic.Value) {
			serve.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				conn, _, _ := http.NewResponseController(w).Hijack()
				conn.Close()
			}))
		}, "get_kpis", false, false},
		"tool failure": {func(*httptest.Server, *atomic.Value) {}, "broken", false, false},
		"unknown tool": {func(*httptest.Server, *atomic.Value) {}, "missing", false, false},
	} {
		var serve atomic.Value
		serve.Store(newHandler())
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serve.Load().(http.HandlerFunc)(w, r)
		}))
		session, err := Open(context.Background(), ts.URL, "secret")
		if err != nil {
			t.Fatal(err)
		}
		tc.change(ts, &serve)
		if tc.again {
			_, _ = session.Call(context.Background(), tc.tool, "")
			for !session.Gone() {
				time.Sleep(time.Millisecond)
			}
		}
		_, err = session.Call(context.Background(), tc.tool, "")
		if err == nil || Lost(err) != tc.lost {
			t.Errorf("%s: lost=%v err=%v", name, Lost(err), err)
		}
		session.Close()
		ts.Close()
	}
}

func TestOneSessionCarriesConcurrentCalls(t *testing.T) {
	var arrived atomic.Int32
	met := make(chan struct{})
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "meet", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			if arrived.Add(1) == 2 {
				close(met)
			}
			select {
			case <-met:
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "met"}}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Second):
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "alone"}}}, nil
			}
		})
	ts := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	t.Cleanup(ts.Close)
	session, err := Open(context.Background(), ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := session.Call(context.Background(), "meet", "")
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestListToolsTellsWhetherASignInWouldHelp(t *testing.T) {
	forbidden := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", resource_metadata="https://x/meta"`)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(forbidden.Close)
	for name, tc := range map[string]struct {
		url     string
		offered bool
	}{
		"fixed token missing":         {newServer(t).URL, false},
		"oauth server":                {mcptest.NewOAuthServer(t).URL + "/mcp", true},
		"signed in, scope too narrow": {forbidden.URL, false},
	} {
		_, err := ListTools(context.Background(), tc.url, "")
		if !errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrSignInOffered) != tc.offered {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

// TestListToolsCancelsTheRequestAtTheDeadline reads the body first: net/http only notices a client gone once it has.
// A read error only means the client already left, which the test waits for anyway.
func TestListToolsCancelsTheRequestAtTheDeadline(t *testing.T) {
	cancelled := make(chan struct{})
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-release:
		}
	}))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := ListTools(ctx, ts.URL, ""); err == nil {
		t.Fatal("expected an error past the deadline")
	}
	select {
	case <-cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("request still open after the deadline")
	}
}

func TestListToolsKeepsTheTokenFromAnotherHost(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(other.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	if _, err := ListTools(context.Background(), redirect.URL, "secret"); err == nil {
		t.Fatal("expected an error from the other host")
	}
	if leaked != "" {
		t.Fatalf("token sent to another host: %q", leaked)
	}
}
