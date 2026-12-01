package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/arkhayds/axolot/internal/mcp"
	"github.com/arkhayds/axolot/internal/provider"
	"github.com/arkhayds/axolot/internal/secret"
	"github.com/arkhayds/axolot/internal/store"
)

func TestValidateMcpServer(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		ok        bool
	}{
		{"sentinelle", "https://sentinelle.example/mcp", true},
		{"my_srv-2", "http://host.docker.internal:8000/mcp", true},
		{"Sentinelle", "https://x/mcp", false},
		{"two words", "https://x/mcp", false},
		{"", "https://x/mcp", false},
		{"sentinelle", "ftp://x/mcp", false},
		{"sentinelle", "/mcp", false},
	} {
		if got := validateMcpServer(tc.name, tc.url) == ""; got != tc.ok {
			t.Errorf("%q %q: valid=%v, want %v", tc.name, tc.url, got, tc.ok)
		}
	}
}

// mcpServerWithToken serves mcpHandlerWithToken, closed with the test.
func mcpServerWithToken(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(mcpHandlerWithToken())
	t.Cleanup(ts.Close)
	return ts
}

// mcpHandlerWithToken serves one tool, answering "kpis", to requests carrying the bearer token "secret".
// Each handler knows only its own sessions: a new one behind the same address is a restarted server.
func mcpHandlerWithToken() http.HandlerFunc {
	server := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "get_kpis", Description: "KPIs", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "kpis"}}}, nil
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

func TestProbeMcpOpensTheSealedToken(t *testing.T) {
	ts := mcpServerWithToken(t)
	box, err := secret.NewBox("test")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("secret")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{Box: box}}

	view := s.probeMcp(context.Background(), store.McpServer{URL: ts.URL, TokenEnc: sealed})
	if view.Error != "" || len(view.Tools) != 1 || view.Tools[0] != (mcpTool{Name: "get_kpis", Description: "KPIs", Mode: "ask"}) {
		t.Fatalf("view=%+v", view)
	}
}

func TestProbeMcpReportsFailures(t *testing.T) {
	ts := mcpServerWithToken(t)
	box, err := secret.NewBox("test")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{Box: box}}

	for name, m := range map[string]store.McpServer{
		"no token":         {URL: ts.URL},
		"unreadable token": {URL: ts.URL, TokenEnc: []byte("garbage")},
	} {
		view := s.probeMcp(context.Background(), m)
		if view.Error == "" || view.Login || view.Tools == nil || len(view.Tools) != 0 {
			t.Errorf("%s: view=%+v", name, view)
		}
	}
}

func TestMcpFailureExplainsCommonCauses(t *testing.T) {
	ts := mcpServerWithToken(t)
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	t.Cleanup(slow.Close)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for name, tc := range map[string]struct {
		url     string
		timeout time.Duration
		want    string
	}{
		"no token":    {ts.URL, time.Second, "Jeton refusé ou manquant"},
		"timeout":     {slow.URL, 50 * time.Millisecond, "Pas de réponse en 5s"},
		"refused":     {closed.URL, time.Second, "Connexion refusée, rien n'écoute à cette adresse"},
		"no such dns": {"http://axolot-nowhere.invalid/mcp", time.Second, "Adresse introuvable"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), tc.timeout)
		_, err := mcp.ListTools(ctx, tc.url, "")
		cancel()
		if got := mcpFailure(err); got != tc.want {
			t.Errorf("%s: got %q for %v", name, got, err)
		}
	}
}

func TestToolModeDefaultsToTheReadOnlyHint(t *testing.T) {
	saved := store.McpServer{ToolModes: map[string]string{"run_sql": "block"}}
	for name, tc := range map[string]struct {
		tool mcp.Tool
		want string
	}{
		"saved wins over the hint": {mcp.Tool{Tool: provider.Tool{Name: "run_sql"}, ReadOnly: true}, "block"},
		"read-only, never set":     {mcp.Tool{Tool: provider.Tool{Name: "get_prism"}, ReadOnly: true}, "allow"},
		"no hint, never set":       {mcp.Tool{Tool: provider.Tool{Name: "write_note"}}, "ask"},
	} {
		if got := toolMode(saved, tc.tool); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestSetMcpToolModeRefusesUnknownModes(t *testing.T) {
	for _, body := range []string{`{"mode":"always"}`, `{"mode":""}`, `{}`} {
		req := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
		req.SetPathValue("id", "1")
		req.SetPathValue("tool", "run_sql")
		rec := httptest.NewRecorder()
		(&Server{}).setMcpToolMode(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", body, rec.Code)
		}
	}
}
