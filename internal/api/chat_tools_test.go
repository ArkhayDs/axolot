package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/arkhayds/axolot/internal/provider"
	"github.com/arkhayds/axolot/internal/secret"
	"github.com/arkhayds/axolot/internal/store"
)

// toolboxServer is a Server able to open sealed tokens, with the sealed token "secret".
func toolboxServer(t *testing.T) (*Server, []byte) {
	t.Helper()
	box, err := secret.NewBox("test")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("secret")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: Config{Box: box}, oauthSources: map[int64]*oauthSource{}}
	s.mcpSessions.open = s.openMcp
	t.Cleanup(func() { s.mcpSessions.closeAll(context.Background()) })
	return s, sealed
}

func TestToolboxOffersEnabledServersToolsUnderTheirName(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)

	tools := s.openToolbox(context.Background(), []store.McpServer{
		{Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed},
		{Name: "off", URL: ts.URL, Enabled: false, TokenEnc: sealed},
	})

	if len(tools.tools) != 1 || tools.tools[0].Name != "sentinelle__get_kpis" || len(tools.warnings) != 0 {
		t.Fatalf("tools=%+v warnings=%v", tools.tools, tools.warnings)
	}
	got, err := tools.call(context.Background(), "sentinelle__get_kpis", `{}`)
	if err != nil || got != "kpis" {
		t.Fatalf("got %q, err %v", got, err)
	}
	if _, err := tools.call(context.Background(), "get_kpis", `{}`); err == nil {
		t.Fatal("unknown tool called")
	}
}

func TestToolboxWarnsAboutServersItCannotOpen(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)

	servers := []store.McpServer{
		{ID: 1, Name: "ok", URL: ts.URL, Enabled: true, TokenEnc: sealed},
		{ID: 2, Name: "down", URL: ts.URL, Enabled: true},
		{ID: 3, Name: "lost", URL: ts.URL, Enabled: true, OAuthEnc: []byte("garbage")},
	}

	want := []string{"down : Jeton refusé ou manquant, outils absents", "lost : connexion requise, outils absents"}
	for turn := range 2 {
		tools := s.openToolbox(context.Background(), servers)
		if !slices.Equal(tools.warnings, want) || len(tools.tools) != 1 {
			t.Fatalf("turn %d: tools=%+v warnings=%v", turn, tools.tools, tools.warnings)
		}
	}
}

// scripted answers each Chat call with the next result or error, repeating the last result once exhausted.
type scripted struct {
	results []provider.ChatResult
	errs    []error
	reqs    []provider.ChatRequest
}

func (p *scripted) Chat(_ context.Context, req provider.ChatRequest, onDelta func(string)) (provider.ChatResult, error) {
	i := len(p.reqs)
	p.reqs = append(p.reqs, req)
	if i < len(p.errs) && p.errs[i] != nil {
		return provider.ChatResult{}, p.errs[i]
	}
	result := p.results[min(i, len(p.results)-1)]
	if result.Output != "" {
		onDelta(result.Output)
	}
	return result, nil
}

func (p *scripted) Embed(context.Context, string, []string) ([][]float32, error) { return nil, nil }

func (p *scripted) Models(context.Context) ([]provider.Model, error) { return nil, nil }

// recorder collects the streamed events.
func recorder() (*[]map[string]any, func(map[string]any)) {
	events := &[]map[string]any{}
	return events, func(e map[string]any) { *events = append(*events, e) }
}

// question is a turn with a single user message.
var question = provider.ChatRequest{Model: "m", Messages: []provider.Message{{Role: "user", Content: "KPIs ?"}}}

func TestToolboxLeavesBlockedToolsOut(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)

	tools := s.openToolbox(context.Background(), []store.McpServer{
		{Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed, ToolModes: map[string]string{"get_kpis": "block"}},
	})

	if len(tools.tools) != 0 || !slices.Equal(tools.blocked, []string{"sentinelle__get_kpis"}) {
		t.Fatalf("tools=%+v blocked=%v", tools.tools, tools.blocked)
	}
	if _, err := tools.call(context.Background(), "sentinelle__get_kpis", `{}`); err == nil {
		t.Fatal("blocked tool called")
	}
}

func TestToolboxDoesNotCallAnOfferedToolBlocked(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)

	tools := s.openToolbox(context.Background(), []store.McpServer{
		{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed, ToolModes: map[string]string{"get_kpis": "block"}},
		{ID: 2, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed, ToolModes: map[string]string{"get_kpis": "allow"}},
	})

	if len(tools.tools) != 1 || len(tools.blocked) != 0 {
		t.Fatalf("tools=%+v blocked=%v", tools.tools, tools.blocked)
	}
}

func TestToolboxNamesASharedBlockedToolOnce(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	blocked := map[string]string{"get_kpis": "block"}

	tools := s.openToolbox(context.Background(), []store.McpServer{
		{ID: 1, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed, ToolModes: blocked},
		{ID: 2, Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed, ToolModes: blocked},
	})

	if !slices.Equal(tools.blocked, []string{"sentinelle__get_kpis"}) {
		t.Fatalf("blocked=%v", tools.blocked)
	}
}

func TestAnswerTellsTheModelWhichToolsAreBlocked(t *testing.T) {
	rag := provider.Message{Role: "system", Content: "Cite tes sources."}
	for name, messages := range map[string][]provider.Message{
		"no instruction":  question.Messages,
		"rag instruction": append([]provider.Message{rag}, question.Messages...),
	} {
		tools := &toolbox{routes: map[string]toolRoute{}, blocked: []string{"srv__run_sql"}}
		model := &scripted{results: []provider.ChatResult{{Output: "Bloqué"}}}
		_, send := recorder()
		req := question
		req.Messages = messages

		if _, err := answer(context.Background(), model, req, tools, send); err != nil {
			t.Fatal(err)
		}
		sent := model.reqs[0].Messages
		if len(sent) != 2 || sent[0].Role != "system" || !strings.Contains(sent[0].Content, "srv__run_sql") {
			t.Fatalf("%s: messages=%+v", name, sent)
		}
		if name == "rag instruction" && !strings.HasPrefix(sent[0].Content, rag.Content) {
			t.Fatalf("rag instruction lost: %q", sent[0].Content)
		}
	}
}

// askedTool is a toolbox whose only tool, sentinelle__get_kpis, waits for the user's click,
// and a model that calls it once then answers "42".
func askedTool(t *testing.T) (*Server, *toolbox, *scripted) {
	t.Helper()
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	tools := s.openToolbox(context.Background(), []store.McpServer{{Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed}})
	model := &scripted{results: []provider.ChatResult{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "sentinelle__get_kpis", Arguments: `{}`}}},
		{Output: "42"},
	}}
	return s, tools, model
}

// clicking answers each approval event after a pause, as the user would.
func clicking(s *Server, allow bool, pause time.Duration, send func(map[string]any)) func(map[string]any) {
	return func(e map[string]any) {
		send(e)
		if e["type"] == "approval" {
			go func() {
				time.Sleep(pause)
				s.approvals.answer(e["id"].(string), allow, false)
			}()
		}
	}
}

func TestAnswerRunsAnAskedToolOnceAllowed(t *testing.T) {
	s, tools, model := askedTool(t)
	events, send := recorder()
	pause := 200 * time.Millisecond

	result, err := answer(context.Background(), model, question, tools, clicking(s, true, pause, send))
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, e := range *events {
		types = append(types, e["type"].(string))
	}
	if !slices.Equal(types, []string{"tool_call", "approval", "tool_result", "delta"}) || (*events)[2]["result"] != "kpis" {
		t.Fatalf("events=%v", *events)
	}
	if tools.waited < pause || result.TotalMs >= pause.Milliseconds() {
		t.Fatalf("waited=%v total=%dms: the wait must be counted apart", tools.waited, result.TotalMs)
	}
}

func TestAnswerTellsTheModelTheUserRefused(t *testing.T) {
	s, tools, model := askedTool(t)
	events, send := recorder()

	if _, err := answer(context.Background(), model, question, tools, clicking(s, false, 0, send)); err != nil {
		t.Fatal(err)
	}
	sent := model.reqs[1].Messages
	if reply := sent[len(sent)-1]; reply.Role != "tool" || reply.Content != "Error: "+errRefused.Error() {
		t.Fatalf("reply=%+v", reply)
	}
	if (*events)[2]["error"] != true || (*events)[2]["refused"] != true {
		t.Fatalf("events=%v", *events)
	}
}

func TestAnswerStopsAskingOnceAlwaysAllowed(t *testing.T) {
	s, tools, model := askedTool(t)
	ids := make(chan string, 1)
	go s.approvals.wait(context.Background(), 0, "get_kpis", func(id string) { ids <- id })
	s.approvals.answer(<-ids, true, true)
	events, send := recorder()

	if _, err := answer(context.Background(), model, question, tools, send); err != nil {
		t.Fatal(err)
	}
	if (*events)[1]["type"] != "tool_result" || (*events)[1]["result"] != "kpis" {
		t.Fatalf("events=%v", *events)
	}
	s.approvals.forget(0, "get_kpis")
	if s.approvals.allowed(0, "get_kpis") {
		t.Fatal("a permission set in the panel must rule again")
	}
}

func TestAnswerGoesOnWithoutTheToolWhenNobodyAnswers(t *testing.T) {
	_, tools, model := askedTool(t)
	tools.approvalMax = 50 * time.Millisecond
	events, send := recorder()

	if _, err := answer(context.Background(), model, question, tools, send); err != nil {
		t.Fatal(err)
	}
	sent := model.reqs[1].Messages
	if reply := sent[len(sent)-1]; reply.Content != "Error: "+errNoApproval.Error() {
		t.Fatalf("reply=%+v", reply)
	}
	if (*events)[2]["error"] != true || (*events)[2]["refused"] != false {
		t.Fatalf("events=%v", *events)
	}
}

func TestAnswerStopsWaitingWhenTheTurnEnds(t *testing.T) {
	_, tools, model := askedTool(t)
	ctx, cancel := context.WithCancel(context.Background())
	_, send := recorder()
	leave := func(e map[string]any) {
		send(e)
		if e["type"] == "approval" {
			cancel()
		}
	}

	if _, err := answer(ctx, model, question, tools, leave); err != nil {
		t.Fatal(err)
	}
	sent := model.reqs[1].Messages
	if reply := sent[len(sent)-1]; reply.Content != "Error: "+context.Canceled.Error() {
		t.Fatalf("reply=%+v", reply)
	}
	if len(tools.approvals.pending) != 0 {
		t.Fatalf("approval left pending: %v", tools.approvals.pending)
	}
}

func TestApprovalTakesOneClick(t *testing.T) {
	s := &Server{}
	ids := make(chan string, 1)
	allowed := make(chan bool, 1)
	go func() {
		allow, _ := s.approvals.wait(context.Background(), 7, "get_kpis", func(id string) { ids <- id })
		allowed <- allow
	}()
	id := <-ids
	post := func(id, body string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/chat/approvals/"+id, strings.NewReader(body))
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		s.answerApproval(rec, req)
		return rec.Code
	}

	if code := post("unknown", `{"allow":true}`); code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", code)
	}
	if code := post(id, `{"allow":false,"always":true}`); code != http.StatusBadRequest {
		t.Fatalf("always with a refusal: %d", code)
	}
	if code := post(id, `{"allow":true}`); code != http.StatusNoContent || !<-allowed {
		t.Fatalf("first click: %d", code)
	}
	if code := post(id, `{"allow":true}`); code != http.StatusNotFound {
		t.Fatalf("second click: %d", code)
	}
}

func TestApprovalNamesTheToolToAlwaysAllow(t *testing.T) {
	var a approvals
	ids := make(chan string, 1)
	go a.wait(context.Background(), 7, "get_kpis", func(id string) { ids <- id })
	id := <-ids

	call, ok := a.find(id)
	if !ok || call.server != 7 || call.tool != "get_kpis" {
		t.Fatalf("call=%+v ok=%v", call, ok)
	}
	if !a.answer(id, true, true) || !a.allowed(7, "get_kpis") {
		t.Fatal("always allow not kept for the running answers")
	}
}

func TestAnswerRunsToolsThenAnswers(t *testing.T) {
	ts := mcpServerWithToken(t)
	s, sealed := toolboxServer(t)
	tools := s.openToolbox(context.Background(), []store.McpServer{
		{Name: "sentinelle", URL: ts.URL, Enabled: true, TokenEnc: sealed, ToolModes: map[string]string{"get_kpis": "allow"}},
	})
	ttft := int64(5)
	model := &scripted{results: []provider.ChatResult{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "sentinelle__get_kpis", Arguments: `{}`}}},
		{Output: "42", TTFTMs: &ttft},
	}}
	events, send := recorder()

	result, err := answer(context.Background(), model, question, tools, send)
	if err != nil {
		t.Fatal(err)
	}
	if len(model.reqs) != 2 || len(model.reqs[0].Tools) != 1 {
		t.Fatalf("requests=%+v", model.reqs)
	}
	sent := model.reqs[1].Messages
	call, reply := sent[len(sent)-2], sent[len(sent)-1]
	if call.Role != "assistant" || len(call.ToolCalls) != 1 || reply.Role != "tool" || reply.Content != "kpis" || reply.ToolCallID != "c1" {
		t.Fatalf("messages=%+v", sent)
	}
	var types []string
	for _, e := range *events {
		types = append(types, e["type"].(string))
	}
	if !slices.Equal(types, []string{"tool_call", "tool_result", "delta"}) || (*events)[1]["result"] != "kpis" || (*events)[1]["error"] != false {
		t.Fatalf("events=%v", *events)
	}
	if result.TTFTMs == nil || *result.TTFTMs < ttft {
		t.Fatalf("ttft=%v", result.TTFTMs)
	}
}

func TestAnswerReturnsToolFailuresToTheModel(t *testing.T) {
	tools := &toolbox{tools: []provider.Tool{{Name: "srv__get_kpis"}}, routes: map[string]toolRoute{}}
	model := &scripted{results: []provider.ChatResult{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "nope", Arguments: `{}`}}},
		{Output: "Désolé"},
	}}
	events, send := recorder()

	if _, err := answer(context.Background(), model, question, tools, send); err != nil {
		t.Fatal(err)
	}
	sent := model.reqs[1].Messages
	if reply := sent[len(sent)-1]; reply.Role != "tool" || !strings.HasPrefix(reply.Content, "Error: ") {
		t.Fatalf("reply=%+v", reply)
	}
	if (*events)[1]["error"] != true {
		t.Fatalf("events=%v", *events)
	}
}

func TestAnswerAddsUpStartupOverItsModelCalls(t *testing.T) {
	tools := &toolbox{tools: []provider.Tool{{Name: "srv__get_kpis"}}, routes: map[string]toolRoute{}}
	ms := func(v int64) *int64 { return &v }
	model := &scripted{results: []provider.ChatResult{
		{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "srv__get_kpis", Arguments: `{}`}}, LoadMs: ms(3000), CLIStartupMs: ms(1200)},
		{Output: "42", LoadMs: ms(10)},
	}}
	_, send := recorder()

	result, err := answer(context.Background(), model, question, tools, send)
	if err != nil {
		t.Fatal(err)
	}
	if result.LoadMs == nil || *result.LoadMs != 3010 || result.CLIStartupMs == nil || *result.CLIStartupMs != 1200 {
		t.Fatalf("load=%v startup=%v", result.LoadMs, result.CLIStartupMs)
	}

	model = &scripted{results: []provider.ChatResult{{Output: "42"}}}
	if result, _ = answer(context.Background(), model, question, tools, send); result.LoadMs != nil || result.CLIStartupMs != nil {
		t.Fatalf("load=%v startup=%v", result.LoadMs, result.CLIStartupMs)
	}
}

// abandoning is a scripted bridge, recording the runs it is told to drop.
type abandoning struct {
	scripted
	dropped []string
}

func (p *abandoning) Abandon(_ context.Context, callID string) error {
	p.dropped = append(p.dropped, callID)
	return nil
}

func TestAnswerDropsTheBridgeRunItGivesUp(t *testing.T) {
	round := provider.ChatResult{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "srv__get_kpis"}, {ID: "c2", Name: "srv__get_kpis"}}}
	for name, tc := range map[string]struct {
		errs    []error
		dropped []string
	}{
		"answered":       {dropped: nil},
		"given up":       {errs: []error{nil, context.Canceled}, dropped: []string{"c1"}},
		"failed at once": {errs: []error{errors.New("down")}, dropped: nil},
	} {
		t.Run(name, func(t *testing.T) {
			tools := &toolbox{tools: []provider.Tool{{Name: "srv__get_kpis"}}, routes: map[string]toolRoute{}}
			model := &abandoning{scripted: scripted{results: []provider.ChatResult{round, {Output: "42"}}, errs: tc.errs}}
			_, send := recorder()

			_, _ = answer(context.Background(), model, question, tools, send)
			if !slices.Equal(model.dropped, tc.dropped) {
				t.Fatalf("dropped=%v, want %v", model.dropped, tc.dropped)
			}
		})
	}
}

func TestAnswerStopsAfterTheRoundCap(t *testing.T) {
	tools := &toolbox{tools: []provider.Tool{{Name: "srv__get_kpis"}}, routes: map[string]toolRoute{}}
	model := &scripted{results: []provider.ChatResult{{ToolCalls: []provider.ToolCall{{ID: "c", Name: "srv__get_kpis"}}}}}
	events, send := recorder()

	if _, err := answer(context.Background(), model, question, tools, send); err == nil || len(model.reqs) != chatMaxRounds {
		t.Fatalf("err=%v after %d calls", err, len(model.reqs))
	}
	if len(*events) != 2*(chatMaxRounds-1) {
		t.Fatalf("the last round's tools ran: %d events", len(*events))
	}
}

func TestRefusesTools(t *testing.T) {
	for _, msg := range []string{
		`{"error":"gemma3:4b does not support tools"}`,
		`"auto" tool choice requires --enable-auto-tool-choice and --tool-call-parser to be set`,
		`tools param requires --jinja flag`,
	} {
		if !refusesTools(errors.New(msg)) {
			t.Errorf("not seen as a refusal: %s", msg)
		}
	}
	if refusesTools(errors.New("connection refused")) {
		t.Error("network error seen as a refusal")
	}
}

func TestAnswerAsksAgainWithoutToolsWhenTheModelHasNone(t *testing.T) {
	tools := &toolbox{tools: []provider.Tool{{Name: "srv__get_kpis"}}, routes: map[string]toolRoute{}}
	model := &scripted{
		errs:    []error{errors.New(`/api/chat returned 400: {"error":"gemma3:4b does not support tools"}`)},
		results: []provider.ChatResult{{}, {Output: "Bonjour"}},
	}
	events, send := recorder()

	if _, err := answer(context.Background(), model, question, tools, send); err != nil {
		t.Fatal(err)
	}
	if len(model.reqs) != 2 || model.reqs[1].Tools != nil {
		t.Fatalf("requests=%+v", model.reqs)
	}
	if first := (*events)[0]; first["type"] != "notice" || first["text"] != "Ce modèle n'appelle pas d'outils" {
		t.Fatalf("events=%v", *events)
	}
}

func TestOfferedName(t *testing.T) {
	long := strings.Repeat("a", 32)
	for tool, want := range map[string]string{
		"get_kpis":              "sentinelle__get_kpis",
		"kpis.get":              "sentinelle__kpis_get",
		"météo":                 "sentinelle__m_t_o",
		strings.Repeat("b", 60): "sentinelle__" + strings.Repeat("b", 52),
	} {
		if got := offeredName("sentinelle", tool); got != want {
			t.Errorf("%q: got %q", tool, got)
		}
	}
	if got := offeredName(long, long); len(got) != 64 {
		t.Errorf("longest name has %d characters", len(got))
	}
}

func TestCutToolResult(t *testing.T) {
	atLimit := strings.Repeat("é", toolResultMax)
	if got := cutToolResult(atLimit); got != atLimit {
		t.Error("result at the limit changed")
	}
	got := cutToolResult(atLimit + "é")
	if !strings.HasPrefix(got, atLimit) || !strings.HasSuffix(got, toolCutNotice) || !utf8.ValidString(got) {
		t.Errorf("cut result ends with %q", got[len(got)-80:])
	}
}
