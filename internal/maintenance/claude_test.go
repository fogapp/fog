package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The bytes below are what anthropic-sdk-go v2.7.0 sent and stored for the
// same calls, captured before this client replaced it. Cases stored then
// must read back and go on exactly as they would have.
const (
	sdkUserMessage   = `{"content":[{"text":"framing \u003cx\u003e \u0026 y","type":"text"},{"text":"brief","type":"text"}],"role":"user"}`
	sdkResultMessage = `{"content":[{"tool_use_id":"tu_1","is_error":true,"content":[{"text":"not run","type":"text"}],"type":"tool_result"},{"tool_use_id":"tu_2","is_error":false,"content":[{"text":"ok \u003cfine\u003e","type":"text"}],"type":"tool_result"},{"text":"hi","type":"text"}],"role":"user"}`
	sdkRequest       = `{"max_tokens":16000,"messages":[` + sdkUserMessage + `,` + sdkResultMessage + `],"model":"claude-opus-5-5","fallbacks":"default","cache_control":{"type":"ephemeral"},"output_config":{"effort":"high"},"system":[{"text":"system \u003cprompt\u003e \u0026 more\n\nThis turn: x","type":"text"}],"tools":[{"input_schema":{"properties":{"count":{"description":"how many","type":"integer"},"old":{"description":"old \u0026 text","type":"string"},"path":{"description":"the path","type":"string"}},"required":["path","old"],"type":"object"},"name":"ws_edit","description":"Edit \u003ca\u003e file"},{"input_schema":{"properties":null,"type":"object"},"name":"noargs","description":"No args"}]}`
	sdkAssistant     = `{"content":[{"signature":"sig","thinking":"hmm \u003cb\u003e","type":"thinking"},{"data":"xyz","type":"redacted_thinking"},{"from":{"model":"claude-opus-5-5"},"to":{"model":"claude-opus-4-8"},"trigger":{"type":"refusal","category":"bio"},"type":"fallback"},{"text":"Looking \u0026 \u003cseeing\u003e.","type":"text"},{"text":"cited","citations":[],"type":"text"},{"id":"tu_1","input":{"alpha":"a\u003cb","n":12345678901234567000,"nested":{"a":[1,2.5],"b":2},"zeta":1},"name":"ws_edit","type":"tool_use"},{"type":"mystery_block","foo":"bar","a":1}],"role":"assistant"}`

	// apiReply is a reply with a block of every kind the conversion knows,
	// and one it doesn't.
	apiReply = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"tool_use","stop_sequence":null,
"usage":{"input_tokens":10,"output_tokens":5,"cache_creation_input_tokens":3,"cache_read_input_tokens":2},
"content":[
 {"type":"thinking","thinking":"hmm <b>","signature":"sig"},
 {"type":"redacted_thinking","data":"xyz"},
 {"type":"fallback","from":{"model":"claude-opus-5-5"},"to":{"model":"claude-opus-4-8"},"trigger":{"type":"refusal","category":"bio"}},
 {"type":"text","text":"Looking & <seeing>.","citations":null},
 {"type":"text","text":"cited","citations":[]},
 {"type":"tool_use","id":"tu_1","name":"ws_edit","input":{"zeta":1,"alpha":"a<b","n":12345678901234567890,"nested":{"b":2,"a":[1,2.5]}}},
 {"type":"mystery_block","foo":"bar","a":1}
]}`
)

// fakeAPI answers each call with the next of its replies, and keeps what
// it was sent.
type fakeAPI struct {
	mu      sync.Mutex
	replies []func(w http.ResponseWriter)
	bodies  []string
	headers []http.Header
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
		http.Error(w, "wrong route "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		return
	}
	f.bodies = append(f.bodies, string(b))
	f.headers = append(f.headers, r.Header.Clone())
	next := f.replies[0]
	f.replies = f.replies[1:]
	next(w)
}

func answer(status int, body string, header ...string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

func testClaude(t *testing.T, replies ...func(w http.ResponseWriter)) (*claude, *fakeAPI) {
	api := &fakeAPI{replies: replies}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	c := newClaude("sk-test")
	c.baseURL = srv.URL
	return c, api
}

func sampleRequest(t *testing.T) *messagesRequest {
	var hist []message
	for _, s := range []string{sdkUserMessage, sdkResultMessage} {
		var m message
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		hist = append(hist, m)
	}
	edit := tool{name: "ws_edit", description: "Edit <a> file", properties: map[string]any{"path": str("the path"), "old": str("old & text"), "count": num("how many")}, required: []string{"path", "old"}}
	bare := tool{name: "noargs", description: "No args"}
	return &messagesRequest{
		Model: "claude-opus-5-5", MaxTokens: 16000,
		System:       []textBlock{newTextBlock("system <prompt> & more\n\nThis turn: x")},
		Messages:     hist,
		Tools:        []toolParam{edit.param(), bare.param()},
		OutputConfig: &outputConfig{Effort: "high"},
		CacheControl: &cacheControl{Type: "ephemeral"},
		Fallbacks:    "default",
		Betas:        []string{"server-side-fallback-2026-07-01"},
	}
}

func TestTheRequestIsWhatTheSDKSent(t *testing.T) {
	c, api := testClaude(t, answer(200, apiReply))
	resp, err := c.New(context.Background(), sampleRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if api.bodies[0] != sdkRequest {
		t.Errorf("request body:\n got %s\nwant %s", api.bodies[0], sdkRequest)
	}
	h := api.headers[0]
	for k, want := range map[string]string{
		"Authorization":     "Bearer sk-test",
		"Anthropic-Version": apiVersion,
		"Anthropic-Beta":    "server-side-fallback-2026-07-01",
		"Content-Type":      "application/json",
	} {
		if got := h.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}

	// The reply goes into the case as the SDK's ToParam stored it.
	if b, _ := json.Marshal(resp.asMessage()); string(b) != sdkAssistant {
		t.Errorf("stored reply:\n got %s\nwant %s", b, sdkAssistant)
	}
	calls := resp.toolCalls()
	if len(calls) != 1 || calls[0].ID != "tu_1" || calls[0].Name != "ws_edit" ||
		string(calls[0].Input) != `{"alpha":"a\u003cb","n":12345678901234567000,"nested":{"a":[1,2.5],"b":2},"zeta":1}` {
		t.Errorf("tool calls = %+v", calls)
	}
	if u := resp.Usage; resp.StopReason != "tool_use" || u.InputTokens+u.OutputTokens+u.CacheCreationInputTokens+u.CacheReadInputTokens != 20 {
		t.Errorf("stop %q, usage %+v", resp.StopReason, u)
	}
}

// What fog writes into a case now is what the SDK wrote.
func TestStoredMessagesAreWhatTheSDKStored(t *testing.T) {
	if b, _ := json.Marshal(userMessage(newTextBlock("framing <x> & y"), newTextBlock("brief"))); string(b) != sdkUserMessage {
		t.Errorf("user message:\n got %s\nwant %s", b, sdkUserMessage)
	}
	b, _ := json.Marshal(userMessage(newToolResultBlock("tu_1", "not run", true), newToolResultBlock("tu_2", "ok <fine>", false), newTextBlock("hi")))
	if string(b) != sdkResultMessage {
		t.Errorf("tool results:\n got %s\nwant %s", b, sdkResultMessage)
	}
}

func TestBusyAndOverloadedAreRetried(t *testing.T) {
	c, api := testClaude(t,
		answer(429, `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"}}`, "retry-after", "0"),
		answer(529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "retry-after-ms", "1"),
		answer(200, apiReply))
	if _, err := c.New(context.Background(), sampleRequest(t)); err != nil {
		t.Fatal(err)
	}
	if len(api.bodies) != 3 || api.bodies[2] != sdkRequest {
		t.Fatalf("%d attempts", len(api.bodies))
	}

	// Two retries, then the error.
	overloaded := answer(529, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "retry-after", "0", "request-id", "req_9")
	c, api = testClaude(t, overloaded, overloaded, overloaded, answer(200, apiReply))
	_, err := c.New(context.Background(), sampleRequest(t))
	var apiErr *apiError
	if !errors.As(err, &apiErr) || apiErr.Status != 529 || len(api.bodies) != 3 {
		t.Fatalf("err = %v after %d attempts", err, len(api.bodies))
	}
	if !strings.Contains(err.Error(), "overloaded_error: Overloaded") || !strings.Contains(err.Error(), "req_9") {
		t.Errorf("err = %q", err)
	}
}

func TestABadRequestIsNotRetried(t *testing.T) {
	c, api := testClaude(t,
		answer(400, `{"type":"error","error":{"type":"invalid_request_error","message":"messages: bad"}}`),
		answer(200, apiReply))
	_, err := c.New(context.Background(), sampleRequest(t))
	if err == nil || len(api.bodies) != 1 || !strings.Contains(err.Error(), "400 Bad Request: invalid_request_error: messages: bad") {
		t.Fatalf("err = %v after %d attempts", err, len(api.bodies))
	}
	// Unless the API says it's worth another go.
	c, api = testClaude(t,
		answer(400, `{}`, "x-should-retry", "true", "retry-after", "0"),
		answer(200, apiReply))
	if _, err := c.New(context.Background(), sampleRequest(t)); err != nil || len(api.bodies) != 2 {
		t.Fatalf("err = %v after %d attempts", err, len(api.bodies))
	}
}

func TestBackoffStaysInBounds(t *testing.T) {
	for n := range 6 {
		d := backoff(n)
		top := min(500<<n, 8000)
		if d.Milliseconds() > int64(top) || d.Milliseconds() < int64(top*3/4)-1 {
			t.Errorf("backoff(%d) = %v", n, d)
		}
	}
}
