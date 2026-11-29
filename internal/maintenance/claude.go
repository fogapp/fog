package maintenance

// This file is the mechanic's line to the model: a small client for the one
// Messages API call it makes, in plain net/http and encoding/json. The call
// is Anthropic's whichever way it goes: think passes it on as written, and
// OpenRouter answers the same API.
//
// The JSON is what the Go SDK (anthropic-sdk-go) sent and stored before
// this client replaced it, key for key: a case's transcript is those
// messages as JSON, and cases written then read back and go on unchanged.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// messenger is the model: the Messages API, or a stand-in.
type messenger interface {
	New(ctx context.Context, req *messagesRequest) (*messagesResponse, error)
}

// messagesRequest is the body of POST /v1/messages, its fields in the
// order the SDK wrote them.
type messagesRequest struct {
	MaxTokens int       `json:"max_tokens"`
	Messages  []message `json:"messages"`
	Model     string    `json:"model"`
	// Fallbacks "default" has a safety decline re-served by the fallback
	// model in the same call (the server-side-fallback beta).
	Fallbacks    string        `json:"fallbacks,omitempty"`
	CacheControl *cacheControl `json:"cache_control,omitempty"`
	OutputConfig *outputConfig `json:"output_config,omitempty"`
	System       []textBlock   `json:"system,omitempty"`
	Tools        []toolParam   `json:"tools,omitempty"`
	// Betas go in the anthropic-beta header, not the body.
	Betas []string `json:"-"`
}

type cacheControl struct {
	Type string `json:"type"`
}

type outputConfig struct {
	Effort string `json:"effort,omitempty"`
}

// toolParam is a custom tool as the API takes it.
type toolParam struct {
	InputSchema inputSchema `json:"input_schema"`
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
}

type inputSchema struct {
	Properties map[string]any `json:"properties"`
	Required   []string       `json:"required,omitempty"`
	Type       string         `json:"type"`
}

// message is one turn of a case's conversation: as the API takes it, and
// as the case stores it. Its blocks stay JSON, so a block of a kind this
// file doesn't know goes back to the API as it came.
type message struct {
	Content []json.RawMessage `json:"content"`
	Role    string            `json:"role"`
}

// userMessage is a user turn of these blocks.
func userMessage(blocks ...any) message {
	m := message{Role: "user", Content: make([]json.RawMessage, 0, len(blocks))}
	for _, b := range blocks {
		raw, _ := json.Marshal(b)
		m.Content = append(m.Content, raw)
	}
	return m
}

type textBlock struct {
	Text string `json:"text"`
	Type string `json:"type"`
}

func newTextBlock(text string) textBlock { return textBlock{Text: text, Type: "text"} }

type toolResultBlock struct {
	ToolUseID string      `json:"tool_use_id"`
	IsError   bool        `json:"is_error"`
	Content   []textBlock `json:"content"`
	Type      string      `json:"type"`
}

func newToolResultBlock(toolUseID, content string, isError bool) toolResultBlock {
	return toolResultBlock{ToolUseID: toolUseID, IsError: isError, Content: []textBlock{newTextBlock(content)}, Type: "tool_result"}
}

// messagesResponse is the part of the API's reply the mechanic reads.
type messagesResponse struct {
	// via is the route that answered, for the case's record; "" from a
	// stand-in.
	via string

	Role       string            `json:"role"`
	Content    []json.RawMessage `json:"content"`
	StopReason string            `json:"stop_reason"`
	Usage      struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	} `json:"usage"`
}

// Stop reasons the turn acts on.
const (
	stopRefusal   = "refusal"
	stopPauseTurn = "pause_turn"
)

// toolCall is a tool call in a reply.
type toolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// toolCalls are the reply's tool calls, in order.
func (r *messagesResponse) toolCalls() []toolCall {
	var out []toolCall
	for _, raw := range r.Content {
		var b struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(raw, &b) != nil || b.Type != "tool_use" {
			continue
		}
		out = append(out, toolCall{ID: b.ID, Name: b.Name, Input: reencode(b.Input)})
	}
	return out
}

// asMessage is the reply as the assistant turn sent back next time: each
// block in the shape the API takes, which for a few kinds is not the shape
// it sent.
func (r *messagesResponse) asMessage() message {
	m := message{Role: r.Role, Content: make([]json.RawMessage, 0, len(r.Content))}
	for _, raw := range r.Content {
		m.Content = append(m.Content, blockParam(raw))
	}
	return m
}

// blockParam turns one reply block into its request form, as the SDK's
// ToParam did: the response-only fields dropped, the rest re-encoded in its
// field order. A kind it doesn't know goes back as it came.
func blockParam(raw json.RawMessage) json.RawMessage {
	var b struct {
		Type        string          `json:"type"`
		Text        string          `json:"text"`
		Citations   json.RawMessage `json:"citations"`
		Thinking    string          `json:"thinking"`
		Signature   string          `json:"signature"`
		Data        string          `json:"data"`
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Input       json.RawMessage `json:"input"`
		ToolsetName *string         `json:"toolset_name"`
		Caller      json.RawMessage `json:"caller"`
		From        *fallbackInfo   `json:"from"`
		To          *fallbackInfo   `json:"to"`
		Trigger     json.RawMessage `json:"trigger"`
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return raw
	}
	var out any
	switch b.Type {
	case "text":
		out = struct {
			Text      string          `json:"text"`
			Citations json.RawMessage `json:"citations,omitempty"`
			Type      string          `json:"type"`
		}{b.Text, nonNull(b.Citations), b.Type}
	case "thinking":
		out = struct {
			Signature string `json:"signature"`
			Thinking  string `json:"thinking"`
			Type      string `json:"type"`
		}{b.Signature, b.Thinking, b.Type}
	case "redacted_thinking":
		out = struct {
			Data string `json:"data"`
			Type string `json:"type"`
		}{b.Data, b.Type}
	case "tool_use":
		out = struct {
			ID          string          `json:"id"`
			Input       json.RawMessage `json:"input,omitempty"`
			Name        string          `json:"name"`
			ToolsetName *string         `json:"toolset_name,omitempty"`
			Caller      json.RawMessage `json:"caller,omitempty"`
			Type        string          `json:"type"`
		}{b.ID, reencode(b.Input), b.Name, b.ToolsetName, nonNull(b.Caller), b.Type}
	case "fallback":
		// Kept where it stands: it marks where one model handed over to the
		// next, and the API checks the turn against it.
		var from, to fallbackInfo
		if b.From != nil {
			from = *b.From
		}
		if b.To != nil {
			to = *b.To
		}
		out = struct {
			From    fallbackInfo    `json:"from"`
			To      fallbackInfo    `json:"to"`
			Trigger json.RawMessage `json:"trigger,omitempty"`
			Type    string          `json:"type"`
		}{from, to, nonNull(b.Trigger), b.Type}
	default:
		return raw
	}
	p, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	return p
}

type fallbackInfo struct {
	Model string `json:"model"`
}

// reencode is a tool call's input as the SDK handed it on: decoded into
// plain Go values and encoded again, so keys sort and numbers are float64.
func reencode(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}

func nonNull(raw json.RawMessage) json.RawMessage {
	if string(raw) == "null" {
		return nil
	}
	return raw
}

// The ways to a model, as a case records the one that answered.
const (
	viaThink      = "think"
	viaAnthropic  = "Anthropic"
	viaOpenRouter = "OpenRouter"
)

// claude calls the Messages API one way, with that way's key.
type claude struct {
	key     string
	baseURL string // "" is the route's own; for Anthropic, or $ANTHROPIC_BASE_URL
	// via is which way this is; "" is Anthropic's own API.
	via string
	// locate finds where the route answers when that moves, as an app's
	// container does; nil is baseURL.
	locate func(ctx context.Context) (string, error)
	http   *http.Client
}

// The API version the SDK pinned when this client replaced it, and its
// call limits: two retries, and ten minutes an attempt (the SDK's figure
// for a non-streaming call of 16k tokens).
const (
	apiVersion     = "2026-10-21"
	defaultBaseURL = "https://api.anthropic.com"
	// OpenRouter answers the Messages API under its own /api.
	openRouterBaseURL = "https://openrouter.ai/api"
	maxRetries        = 2
	attemptTimeout    = 10 * time.Minute
)

func newClaude(key string) *claude {
	t := http.DefaultTransport.(*http.Transport).Clone()
	// A server that takes the request and never answers would hang the turn.
	t.ResponseHeaderTimeout = attemptTimeout
	return &claude{key: key, http: &http.Client{Transport: t}}
}

// newOpenRouter calls OpenRouter with a key of its own.
func newOpenRouter(key string) *claude {
	c := newClaude(key)
	c.via, c.baseURL = viaOpenRouter, openRouterBaseURL
	return c
}

// newThink calls think, wherever it answers now, with the key it minted.
func newThink(key string, locate func(ctx context.Context) (string, error)) *claude {
	c := newClaude(key)
	c.via, c.locate = viaThink, locate
	return c
}

// openRouterModel is a model as OpenRouter names it. It goes by maker and
// model, with a dot in the version: claude-opus-5-5 is
// anthropic/claude-opus-5.5 there, and a dated snapshot goes by its undated
// name. A name already written its way is left alone.
func openRouterModel(id string) string {
	if strings.Contains(id, "/") {
		return id
	}
	return "anthropic/" + versionRE.ReplaceAllString(datedRE.ReplaceAllString(id, ""), "$1.$2")
}

var (
	datedRE   = regexp.MustCompile(`-\d{8}$`)
	versionRE = regexp.MustCompile(`(\d)-(\d)`)
)

// apiError is the API refusing a call.
type apiError struct {
	Status    int
	RequestID string
	Type      string
	Message   string
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("%d %s", e.Status, http.StatusText(e.Status))
	if e.Type != "" || e.Message != "" {
		msg += ": " + strings.TrimPrefix(e.Type+": "+e.Message, ": ")
	}
	if e.RequestID != "" {
		msg += " (request " + e.RequestID + ")"
	}
	return msg
}

// unreached is a call that got no answer: the route couldn't be found, or
// didn't pick up.
type unreached struct{ err error }

func (u *unreached) Error() string { return u.err.Error() }
func (u *unreached) Unwrap() error { return u.err }

// thinkErrorType is how think marks a refusal as its own, and not the
// provider's passed on.
const thinkErrorType = "think"

// routes is the mechanic's ways to a model, in the order it tries them:
// think, then a key of its own. The second is there for when the first is
// what's broken, so it answers only when think couldn't be asked.
type routes struct {
	think, direct messenger
	log           *slog.Logger
}

func (r *routes) New(ctx context.Context, req *messagesRequest) (*messagesResponse, error) {
	if r.think == nil {
		return r.direct.New(ctx, req)
	}
	resp, err := r.think.New(ctx, req)
	if err == nil {
		return resp, nil
	}
	if r.direct == nil || ctx.Err() != nil || !thinkFailed(err) {
		return nil, fmt.Errorf("through think: %w", err)
	}
	if r.log != nil {
		r.log.Warn("mechanic: think couldn't be asked, using the mechanic's own key", "err", err)
	}
	resp, derr := r.direct.New(ctx, req)
	if derr != nil {
		return nil, fmt.Errorf("through think: %w; and with the mechanic's own key: %w", err, derr)
	}
	return resp, nil
}

// thinkFailed is whether a call through think failed because of think: it
// couldn't be reached, or answered for itself that it can't serve this
// (the key isn't known, the mechanic isn't allowed frontier models there,
// think has no provider for the model, or think is in trouble). What the
// provider behind it said — a request it refuses, a rate limit — would be
// said to the mechanic's own key too. And think's spending cap is the
// operator's limit on what frontier models may cost: the mechanic doesn't
// step around it.
func thinkFailed(err error) bool {
	var api *apiError
	if !errors.As(err, &api) {
		// No answer, or one that isn't the API's.
		return true
	}
	if api.Type != thinkErrorType {
		return false
	}
	switch api.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return api.Status >= 500
}

// New makes the call, retrying what the API marks as worth another try.
func (c *claude) New(ctx context.Context, req *messagesRequest) (*messagesResponse, error) {
	if c.via == viaOpenRouter {
		// The same call under OpenRouter's name for the model, without what
		// only Anthropic's own API is known to take: the fallback beta, and
		// the field it adds. A safety decline then ends the turn.
		direct := *req
		direct.Model, direct.Fallbacks, direct.Betas = openRouterModel(req.Model), "", nil
		req = &direct
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	base := c.baseURL
	switch {
	case c.locate != nil:
		if base, err = c.locate(ctx); err != nil {
			return nil, &unreached{err}
		}
	case base == "":
		base = defaultBaseURL
		if v, ok := os.LookupEnv("ANTHROPIC_BASE_URL"); ok && v != "" {
			base = v
		}
	}
	url := strings.TrimSuffix(base, "/") + "/v1/messages"
	for attempt := 0; ; attempt++ {
		resp, retry, wait, err := c.try(ctx, url, body, req.Betas)
		if err == nil {
			resp.via = cmp.Or(c.via, viaAnthropic)
			return resp, nil
		}
		if !retry || attempt >= maxRetries {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if wait < 0 {
			wait = backoff(attempt)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// try is one attempt. retry says whether another could go better, and wait
// how long the API asked to be left first (-1 when it didn't say).
func (c *claude) try(ctx context.Context, url string, body []byte, betas []string) (_ *messagesResponse, retry bool, wait time.Duration, _ error) {
	wait = -1
	actx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	r, err := http.NewRequestWithContext(actx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, false, wait, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Authorization", "Bearer "+c.key)
	// OpenRouter has no say in Anthropic's API versions; it's sent what it
	// asks for and no more.
	if c.via != viaOpenRouter {
		r.Header.Set("anthropic-version", apiVersion)
	}
	if len(betas) > 0 {
		r.Header.Set("anthropic-beta", strings.Join(betas, ","))
	}
	res, err := c.http.Do(r)
	if err != nil {
		// No answer at all, or this attempt's time ran out: worth another,
		// unless the turn itself is over.
		return nil, ctx.Err() == nil, wait, &unreached{err}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, ctx.Err() == nil && res.Header.Get("x-should-retry") != "false", wait, err
	}
	if res.StatusCode >= 400 {
		e := &apiError{Status: res.StatusCode, RequestID: res.Header.Get("request-id")}
		var body struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &body) == nil {
			e.Type, e.Message = body.Error.Type, body.Error.Message
		} else {
			e.Message = strings.TrimSpace(string(data))
		}
		switch res.Header.Get("x-should-retry") {
		case "true":
			retry = true
		case "false":
			retry = false
		default:
			s := res.StatusCode
			retry = s == http.StatusRequestTimeout || s == http.StatusConflict || s == http.StatusTooManyRequests || s >= 500
		}
		if d, ok := retryAfter(res.Header); ok {
			wait = d
		}
		return nil, retry, wait, e
	}
	var out messagesResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, false, wait, fmt.Errorf("the API's reply doesn't read: %w", err)
	}
	return &out, false, wait, nil
}

// retryAfter is how long the API asked to be left: retry-after-ms, or
// retry-after in seconds or as a date.
func retryAfter(h http.Header) (time.Duration, bool) {
	if v := h.Get("retry-after-ms"); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil {
			return max(0, time.Duration(ms*float64(time.Millisecond))), true
		}
	}
	if v := h.Get("retry-after"); v != "" {
		if s, err := strconv.ParseFloat(v, 64); err == nil {
			return max(0, time.Duration(s*float64(time.Second))), true
		}
		if t, err := http.ParseTime(v); err == nil {
			return max(0, time.Until(t)), true
		}
	}
	return 0, false
}

// backoff is the wait before retry n+1 when the API named none: half a
// second doubling to eight, less up to a quarter of jitter.
func backoff(n int) time.Duration {
	d := min(time.Duration(float64(500*time.Millisecond)*float64(int(1)<<n)), 8*time.Second)
	return d - time.Duration(rand.Int64N(int64(d/4)))
}
