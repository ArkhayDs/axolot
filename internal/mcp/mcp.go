// Package mcp reaches MCP servers over streamable HTTP, lists their tools and calls them.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"syscall"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/arkhayds/axolot/internal/provider"
)

// client identifies Axolot to every server.
var client = sdk.NewClient(&sdk.Implementation{Name: "axolot", Version: "1"}, nil)

// ListTools connects to a server, lists all its tools, then closes the session.
// @param token - plain bearer token, empty when the server needs none
func ListTools(ctx context.Context, endpoint, token string) ([]Tool, error) {
	session, err := Open(ctx, endpoint, token)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	return session.Tools(ctx)
}

// Tool is a server's tool as a model is offered it, with what the server says of its effects.
type Tool struct {
	provider.Tool
	// ReadOnly: the server declares the tool changes nothing (readOnlyHint), a claim Axolot cannot check.
	ReadOnly bool
}

// Session is an open connection to one server; the caller closes it.
type Session struct {
	session *sdk.ClientSession
	gone    chan struct{}
}

// Open connects to a server in request-response mode: no standing SSE stream, no reconnect.
// The context bounds the handshake only; the session lives until Close.
// @param token - plain bearer token, empty when the server needs none
func Open(ctx context.Context, endpoint, token string) (*Session, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", endpoint, err)
	}
	httpClient := &http.Client{Transport: auth{token: token, host: parsed.Host, next: http.DefaultTransport}}
	transport := &sdk.StreamableClientTransport{Endpoint: endpoint, HTTPClient: httpClient, DisableStandaloneSSE: true, MaxRetries: -1}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", endpoint, err)
	}
	s := &Session{session: session, gone: make(chan struct{})}
	go func() {
		session.Wait()
		close(s.gone)
	}()
	return s, nil
}

// Close ends the session.
func (s *Session) Close() error {
	return s.session.Close()
}

// Gone tells whether the connection has ended, closed by either side.
func (s *Session) Gone() bool {
	select {
	case <-s.gone:
		return true
	default:
		return false
	}
}

// Tools lists the server's tools.
func (s *Session) Tools(ctx context.Context) ([]Tool, error) {
	tools := []Tool{}
	for tool, err := range s.session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("list tools: %w", err)
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("encode schema of %s: %w", tool.Name, err)
		}
		tools = append(tools, Tool{
			Tool:     provider.Tool{Name: tool.Name, Description: tool.Description, Parameters: schema},
			ReadOnly: tool.Annotations != nil && tool.Annotations.ReadOnlyHint,
		})
	}
	return tools, nil
}

// Call runs one tool and returns its text; a tool reporting a failure gives an error carrying that text.
// shortcut: images and other non-text content are dropped, read them if a server answers with some.
// @param arguments - JSON object written by the model, empty for none
func (s *Session) Call(ctx context.Context, name, arguments string) (string, error) {
	args := map[string]any{}
	if strings.TrimSpace(arguments) != "" {
		if err := json.Unmarshal([]byte(arguments), &args); err != nil {
			return "", fmt.Errorf("arguments are not a JSON object: %w", err)
		}
	}
	// "null" empties the map to nil, sent as null: servers checking the schema refuse it.
	if args == nil {
		args = map[string]any{}
	}
	gone := s.Gone()
	result, err := s.session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		if gone && errors.Is(err, sdk.ErrConnectionClosed) {
			err = fmt.Errorf("%w: %w", errNotSent, err)
		}
		return "", fmt.Errorf("call %s: %w", name, err)
	}
	var texts []string
	for _, content := range result.Content {
		if text, ok := content.(*sdk.TextContent); ok {
			texts = append(texts, text.Text)
		}
	}
	text := strings.Join(texts, "\n")
	if result.IsError {
		return "", errors.New(cmp.Or(text, "the tool failed without saying why"))
	}
	return text, nil
}

// ErrUnauthorized reports a server refusing the token, or asking for one.
var ErrUnauthorized = errors.New("unauthorized")

// Lost tells whether a call failed before reaching the server's tool: session unknown to the server or ended before
// the call, server down or token refused. A new session may then retry it. A connection cut or a timeout mid-call is
// never lost, since the tool may have run.
func Lost(err error) bool {
	return errors.Is(err, sdk.ErrSessionMissing) || errors.Is(err, errNotSent) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, ErrUnauthorized)
}

// errNotSent marks a call made on a session already ended, which never left Axolot.
var errNotSent = errors.New("session ended before the call")

// ErrSignInOffered is a 401 naming the server's OAuth metadata: a browser sign-in could get a token.
// shortcut: servers publishing their metadata only at the well-known URL, without the header, are missed; probe it if one shows up.
var ErrSignInOffered = fmt.Errorf("%w: browser sign-in offered", ErrUnauthorized)

// auth adds the token to requests for the server's own host and turns a 401 or 403 into ErrUnauthorized.
// The transport sees every redirect hop, so http.Client's own cross-host header stripping never applies here.
type auth struct {
	token string
	host  string
	next  http.RoundTripper
}

// RoundTrip sends the request, carrying the token only while it stays on the server's host.
func (a auth) RoundTrip(r *http.Request) (*http.Response, error) {
	if a.token != "" && r.URL.Host == a.host {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+a.token)
	}
	resp, err := a.next.RoundTrip(r)
	if err != nil || (resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden) {
		return resp, err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized && offersSignIn(resp.Header) {
		return nil, ErrSignInOffered
	}
	return nil, ErrUnauthorized
}

// offersSignIn tells whether a 401 points to the server's OAuth metadata.
func offersSignIn(h http.Header) bool {
	challenges, err := oauthex.ParseWWWAuthenticate(h.Values("WWW-Authenticate"))
	return err == nil && slices.ContainsFunc(challenges, func(c oauthex.Challenge) bool { return c.Params["resource_metadata"] != "" })
}
