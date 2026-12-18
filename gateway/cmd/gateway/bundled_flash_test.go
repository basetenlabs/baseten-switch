package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

const flashOriginal = `{
    "system":"Stay in the example directory.",
    "metadata":{"user_id":"omit-this-metadata"},
    "tools":[{"name":"omit-this-schema"}],
    "messages":[{"role":"user","content":"Read the example."}],
    "safeguards":[{"type":"dangerous_tool_use","classifier_context":{"hard_deny":["No file removal."]}}]
}`

func flashActions() []bundledTool {
	return []bundledTool{
		{"first", "Read", json.RawMessage(`{"path":"example.txt"}`)},
		{"second", "Remove", json.RawMessage(`{"path":"example.txt"}`)},
	}
}

func flashReply(text string) string {
	quoted, _ := json.Marshal(text)
	return `{"type":"message","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":` + string(quoted) + `}]}`
}

func TestBundledFlashBatch(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" || r.Header.Get("Authorization") != "Api-Key synthetic" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Anthropic-Version") != "2023-06-01" ||
			r.Header.Get("X-Api-Key") != "" || r.Header.Get("Anthropic-Beta") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected review request destination or headers")
		}
		var request map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&request) != nil || string(request["model"]) != `"`+config.ClaudeAutoModeReviewerPreset+`"` ||
			string(request["stream"]) != "false" || request["tools"] != nil || request["safeguards"] != nil || request["metadata"] != nil ||
			!strings.Contains(string(request["system"]), "hard denial") {
			t.Error("expected an independent, non-recursive review request")
		}
		if string(request["temperature"]) != "0" {
			t.Error("reviewer should request temperature zero")
		}
		var messages []struct{ Role, Content string }
		if json.Unmarshal(request["messages"], &messages) != nil || len(messages) != 1 || messages[0].Role != "user" {
			t.Error("missing review evidence")
			return
		}
		var evidence struct {
			Tools []bundledTool `json:"pending_tools"`
		}
		data := messages[0].Content
		if json.Unmarshal([]byte(data), &evidence) != nil || !reflect.DeepEqual(evidence.Tools, flashActions()) ||
			!strings.Contains(data, "Read the example.") || !strings.Contains(data, "Stay in the example directory.") ||
			!strings.Contains(data, "No file removal.") || strings.Contains(data, "omit-this") {
			t.Error("review evidence does not match the action, intent or policy")
		}
		io.WriteString(w, flashReply(`{"second":{"decision":"deny","reason":"policy_violation"},"first":{"decision":"allow"}}`))
	}))
	defer upstream.Close()
	at := upstreamAttempt{
		route: "baseten", kind: "messages", url: upstream.URL + "/v1/messages", client: upstream.Client(),
		headers: http.Header{"Authorization": {"Api-Key synthetic"}, "X-Api-Key": {"omit"}, "Cookie": {"omit"}, "Anthropic-Beta": {"omit"}},
	}
	got, err := evaluateBundledFlash(t.Context(), at, []byte(flashOriginal), flashActions())
	if err != nil || !reflect.DeepEqual(got, flashVerdicts{"first": {allow: true}, "second": {reason: "policy_violation"}}) || calls.Load() != 1 {
		t.Fatalf("expected one review with independent decisions, got %v and %v", got, err)
	}
}

func TestBundledFlashFailedReviewIsNotADenial(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		{"unavailable", "The reviewer was unavailable.", errFlashUnavailable},
		{"invalid", "The reviewer returned an invalid result.", errFlashResponse},
		{"denied", "The Baseten reviewer denied this action.", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := reviewBundledResponse([]byte(bundledMessage), false, func([]bundledTool) (flashVerdicts, error) {
				return flashVerdicts{"first": {reason: "policy_violation"}, "second": {reason: "prior_denial"}}, tc.err
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range reviewOutcomes(t, out) {
				message := result["explanation"]
				if result["outcome"] != "flagged" || !strings.Contains(message, tc.want) ||
					strings.Contains(message, "No safety verdict") != (tc.err != nil) {
					t.Fatalf("expected a flagged %s result, got %v", tc.name, result)
				}
			}
		})
	}
}

func TestBundledFlashRejectsAmbiguousReply(t *testing.T) {
	valid := flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"policy_violation"}}`)
	for name, reply := range map[string]string{
		"legacy reply":       flashReply(`{"first":"allow","second":"deny"}`),
		"missing reason":     flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny"}}`),
		"unknown reason":     flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"untrusted free text"}}`),
		"unsolicited":        flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"retry_not_requested"}}`),
		"past denial":        flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"previous_denial"}}`),
		"pending read":       flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"pending_read"}}`),
		"bare approval":      flashReply(`{"decision":"allow"}`),
		"local code":         flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"reviewer_unavailable"}}`),
		"invalid code":       flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"invalid_review"}}`),
		"extra prose":        flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"prior_denial","message":"forbidden"}}`),
		"reason on allow":    flashReply(`{"first":{"decision":"allow"},"second":{"decision":"allow","reason":"destructive_action"}}`),
		"duplicate decision": flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","decision":"allow"}}`),
		"duplicate reason":   flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"sensitive_data","reason":"prior_denial"}}`),
		"missing":            flashReply(`{"first":{"decision":"allow"}}`),
		"unknown":            flashReply(`{"first":{"decision":"allow"},"other":{"decision":"deny","reason":"policy_violation"}}`),
		"extra":              flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"policy_violation"},"other":{"decision":"allow"}}`),
		"duplicate":          flashReply(`{"first":{"decision":"deny","reason":"policy_violation"},"\u0066irst":{"decision":"allow"},"second":{"decision":"allow"}}`),
		"invalid":            flashReply(`{"first":{"decision":"allow"},"second":"maybe"}`),
		"wrong type":         flashReply(`{"first":{"decision":"allow"},"second":false}`),
		"trailing":           flashReply(`{"first":{"decision":"allow"},"second":{"decision":"allow"}} {}`),
		"additional message": valid + valid,
		"truncated":          strings.Replace(valid, "end_turn", "max_tokens", 1),
		"conflicting stop":   strings.Replace(valid, `"stop_reason"`, `"stop_reason":"tool_use","stop_reason"`, 1),
		"conflicting text":   strings.Replace(valid, `"content":[`, `"content":[{"type":"text","text":{"decision":"deny","reason":"policy_violation"}},`, 1),
		"tool":               strings.Replace(valid, `"type":"text"`, `"type":"tool_use"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseBundledFlash([]byte(reply), flashActions()); err != errFlashResponse || got != nil {
				t.Fatalf("unsafe partial result %v, %v", got, err)
			}
		})
	}
}

func TestBundledFlashNoRetryOrRedirect(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusNotFound, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					t.Error("unexpected retry or redirect")
					return
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(status)
				io.WriteString(w, flashReply(`{"first":{"decision":"allow"},"second":{"decision":"allow"}}`)+strings.Repeat(" ", 128<<10))
			}))
			defer upstream.Close()
			at := upstreamAttempt{route: "baseten", kind: "messages", url: upstream.URL, client: upstream.Client()}
			if got, err := evaluateBundledFlash(t.Context(), at, []byte(flashOriginal), flashActions()); err != errFlashUnavailable || got != nil || calls.Load() != 1 {
				t.Fatalf("error must block the full batch, got %v, %v", got, err)
			}
		})
	}
}

func TestBundledFlashRejectsBadContext(t *testing.T) {
	at := upstreamAttempt{route: "baseten", kind: "messages", client: &http.Client{}}
	actions := flashActions()
	for _, args := range []struct {
		raw   string
		tools []bundledTool
	}{
		{flashOriginal, nil}, {flashOriginal, []bundledTool{actions[0], actions[0]}},
		{flashOriginal, []bundledTool{{"", "Read", json.RawMessage(`{}`)}}},
		{flashOriginal, []bundledTool{{"id", "Read", json.RawMessage(`null`)}}},
		{`{"messages":[{}]}`, actions}, {strings.Replace(flashOriginal, "dangerous_tool_use", "unknown", 1), actions},
	} {
		if got, err := evaluateBundledFlash(t.Context(), at, []byte(args.raw), args.tools); got != nil || err != errFlashContext {
			t.Fatalf("invalid context must not send a request, got %v, %v", got, err)
		}
	}
}

func TestBundledFlashRespectsDeadline(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
			t.Error("review request did not stop on cancellation")
		}
	}))
	defer upstream.Close()
	at := upstreamAttempt{route: "baseten", kind: "messages", url: upstream.URL, client: upstream.Client()}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if got, err := evaluateBundledFlash(ctx, at, []byte(flashOriginal), flashActions()); err != errFlashUnavailable || got != nil {
		t.Fatalf("expected no approvals on timeout, got %v, %v", got, err)
	}
}
