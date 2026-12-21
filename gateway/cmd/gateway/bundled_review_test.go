package gateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
)

func TestBundledReviewThroughGateway(t *testing.T) {
	const mainModel = "zai-org/GLM-5.4"
	const alias = "claude-baseten-alpha"
	const reviewer = config.ClaudeAutoModeReviewerPreset
	for _, tc := range []struct {
		name, preset, model           string
		optIn, beta, fail, wantReview bool
	}{
		{"review", reviewer, mainModel, true, true, false, true},
		{"unavailable", reviewer, mainModel, true, true, true, true},
		{"existing standalone opt-in", reviewer, mainModel, false, true, false, false},
		{"custom reviewer", "example/Other", mainModel, true, true, false, false},
		{"client off", "", mainModel, true, true, false, false},
		{"other model", reviewer, "example/Other", true, true, false, true},
		{"other model unavailable reviewer", reviewer, "example/Other", true, true, true, true},
		{"same main and reviewer", reviewer, reviewer, true, true, false, true},
		{"same main and reviewer unavailable", reviewer, reviewer, true, true, true, true},
		{"no beta", reviewer, mainModel, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mains, reviews, natives atomic.Int32
			native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				natives.Add(1)
				w.WriteHeader(500)
			}))
			defer native.Close()
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					Model      string
					Safeguards []json.RawMessage
				}
				if json.NewDecoder(r.Body).Decode(&input) != nil {
					t.Error("bad request")
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case input.Model == tc.model && len(input.Safeguards) == 1:
					mains.Add(1)
					_, _ = io.WriteString(w, bundledMessage)
				case input.Model == reviewer:
					reviews.Add(1)
					if len(input.Safeguards) != 0 {
						t.Error("recursive review")
					}
					if tc.fail {
						w.WriteHeader(404)
						return
					}
					_, _ = io.WriteString(w, flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"policy_violation"}}`))
				default:
					t.Error("unexpected model")
					w.WriteHeader(400)
				}
			}))
			defer up.Close()
			g, cl := noNativeTestGateway(t, up.URL, native.URL)
			cl.cfg.ModelAliases[alias] = tc.model
			cl.cfg.AutoModeClassifierModel = tc.preset
			cl.cfg.AutoModeServerReview = tc.optIn
			body := `{"model":"` + alias + `","max_tokens":128,` + flashOriginal[1:]
			r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer baseten-switch-local")
			if tc.beta {
				r.Header.Set("Anthropic-Beta", "other, dangerous-tool-use-2026-09-03")
			}
			w := httptest.NewRecorder()
			g.handleClient(cl, w, r)
			if w.Code != 200 || mains.Load() != 1 || natives.Load() != 0 {
				t.Fatalf("status %d generation %d native %d", w.Code, mains.Load(), natives.Load())
			}
			if !tc.wantReview {
				if reviews.Load() != 0 || bytes.Contains(w.Body.Bytes(), []byte("safeguard_results")) {
					t.Fatal("unexpected bundled review")
				}
				return
			}
			result := reviewOutcomes(t, w.Body.Bytes())
			if reviews.Load() != 1 || result["second"]["outcome"] != "flagged" || result["first"]["outcome"] != map[bool]string{true: "flagged", false: "not_flagged"}[tc.fail] {
				t.Fatal("unexpected reviewer decision or count")
			}
			if !tc.fail && !strings.Contains(result["second"]["explanation"], "The action conflicts with a permission rule.") {
				t.Fatal("missing inline reason")
			}
			if tc.fail && !strings.Contains(result["first"]["explanation"], "unavailable") {
				t.Fatal("reviewer outage indistinguishable from policy denial")
			}
		})
	}
}

func TestBundledOptInPreservesStandaloneChecks(t *testing.T) {
	const model = config.ClaudeAutoModeReviewerPreset
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var check struct {
			Model      string
			Safeguards json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&check) != nil || check.Model != model || check.Safeguards != nil {
			t.Error("standalone request changed")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"type":"message","content":[{"type":"text","text":"review"}]}`)
	}))
	defer up.Close()
	g, desktop := noNativeTestGateway(t, up.URL, "http://127.0.0.1:0")
	const alias = "claude-baseten-alpha"
	desktop.cfg.AutoModeClassifierModel = model
	desktop.cfg.AutoModeServerReview = true
	desktop.cfg.ModelAliases[alias] = model
	r := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(syntheticAutoPermissionBody(DesktopModelID(alias, model))))
	r.Header.Set("Authorization", "Bearer baseten-switch-local")
	w := httptest.NewRecorder()
	g.handleClient(desktop, w, r)
	if w.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("Desktop standalone status %d calls %d", w.Code, calls.Load())
	}
	code := resolvedAnthropicBaseten(t)
	code.HasGlobalRoutingGate = true
	code.GlobalRoutingEnabled = true
	code.AutoModeClassifierModel = model
	code.AutoModeServerReview = true
	code.DefaultModel = "example/generation"
	g, admin, _ := newGateway(t, testConfig(t, up.URL, "http://127.0.0.1:0"), code)
	defer admin.Close()
	stop := start(t, g)
	defer stop()
	resp, _ := postMessagesBody(t, g, syntheticAutoPermissionBody(model))
	if resp.StatusCode != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("Code standalone status %d calls %d", resp.StatusCode, calls.Load())
	}
}

func TestBundledClientIsolation(t *testing.T) {
	code := resolvedClientConfig{Name: "claude-code", AutoModeServerReview: true, HasGlobalRoutingGate: true, GlobalRoutingEnabled: true, AutoModeClassifierModel: config.ClaudeAutoModeReviewerPreset}
	desktop := resolvedClientConfig{Name: config.ClaudeDesktopClientName, NativeDisabled: true}
	if !bundledClient(code) || bundledClient(desktop) {
		t.Fatal("Code only")
	}
	desktop.AutoModeClassifierModel = code.AutoModeClassifierModel
	desktop.AutoModeServerReview = true
	code.GlobalRoutingEnabled = false
	if bundledClient(code) || !bundledClient(desktop) {
		t.Fatal("Desktop only")
	}
	code.GlobalRoutingEnabled = true
	code.Name = "other"
	if bundledClient(code) {
		t.Fatal("non-Claude client")
	}
	at := upstreamAttempt{route: "anthropic", kind: "messages", modelForCost: "zai-org/GLM-5.4", headers: make(http.Header)}
	h := make(http.Header)
	h.Set("Anthropic-Beta", "dangerous-tool-use-2026-09-03")
	at.enableBundledReview(h, []byte(flashOriginal))
	if len(at.bundledRequest) > 0 {
		t.Fatal("native provider must remain unchanged")
	}
	at.route = "baseten"
	at.normalizeAnthropicUsage = true
	for _, other := range []upstreamAttempt{
		{kind: "messages", route: "baseten", normalizeAnthropicUsage: true},
		{kind: "messages", route: "baseten", modelForCost: "example/Other", translate: true},
		{kind: "responses", route: "baseten", modelForCost: "example/Other", normalizeAnthropicUsage: true},
	} {
		other.headers = make(http.Header)
		other.enableBundledReview(h, []byte(flashOriginal))
		if len(other.bundledRequest) != 0 {
			t.Fatal("unsupported request entered server review")
		}
	}
	at.enableBundledReview(h, []byte(`{"safeguards":[{"type":"other"}]}`))
	if len(at.bundledRequest) > 0 {
		t.Fatal("unrequested safety check")
	}
}

func TestBundledReasonsLinkReviewToRequest(t *testing.T) {
	for _, tc := range []struct {
		name, reply, code string
		status            int
	}{
		{"reported", `{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"missing_script"}}`, "missing_script", 200},
		{"invalid", `{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"secret content"}}`, "invalid_review", 200},
		{"unavailable", "", "reviewer_unavailable", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, flashReply(tc.reply))
			}))
			defer upstream.Close()
			src := strings.ReplaceAll(bundledMessage, `"name":"Read"`, `"name":"private-tool"`)
			src = strings.Replace(src, `"name":"private-tool"`, `"name":"Read"`, 1)
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(src))}
			original := &telemetryRequestCaptureV1{}
			at := upstreamAttempt{route: "baseten", kind: "messages", url: upstream.URL, client: upstream.Client(), bundledRequest: []byte(flashOriginal), telemetryRequest: original}
			if err := at.attachBundledReview(t.Context(), resp); err != nil {
				t.Fatal(err)
			}
			out, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			result := reviewOutcomes(t, out)
			review := at.telemetryRequest.autoModeReview.ValidatedCopy()
			if original.autoModeReview != nil || review == nil || len(review.Decisions) != 2 {
				t.Fatal("missing or shared review")
			}
			entry := review.Decisions[1]
			if entry.Tool != "Other" || entry.Decision != "deny" || entry.Reason != tc.code || result["second"]["explanation"] != (flashVerdict{reason: tc.code}).inline() {
				t.Fatal("inline and Requests reasons diverged")
			}
			if (review.Decisions[0].Decision == "allow") != (tc.name == "reported") || (result["first"]["outcome"] == "not_flagged") != (tc.name == "reported") {
				t.Fatal("unexpected partial allow on failure")
			}
			raw, _ := json.Marshal(review)
			for _, forbidden := range []string{"secret content", "private-tool", "offset", "first", "second"} {
				if bytes.Contains(raw, []byte(forbidden)) {
					t.Fatal("unsafe content in review metadata")
				}
			}
			if bytes.Contains(out, []byte("secret content")) {
				t.Fatal("unvalidated model content in client explanation")
			}
		})
	}
}

// A slow generation must not delay visible text. A slow review must not expose
// even the first tool block, including when the final verdict is malformed.
func TestBundledProgressiveRelay(t *testing.T) {
	const model = "zai-org/GLM-5.4"
	const alias = "claude-baseten-alpha"
	const prefix = bundledStreamStart +
		"data: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"text_delta\",\"text\":\"early text\"}}\n\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":2}\n\n"
	for _, tc := range []struct {
		name, tail  string
		review, bad bool
	}{
		{"tools", bundledStreamCalls + bundledStreamEnd, true, false},
		{"text alone", strings.Replace(bundledStreamEnd, "tool_use", "end_turn", 1), false, false},
		{"truncated", bundledStreamCalls, false, true},
		{"incomplete verdict", bundledStreamCalls + strings.Replace(bundledStreamEnd, "\"stop_reason\"", "\"safeguard_results\":[],\"stop_reason\"", 1), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := make(chan struct{})
			var checked atomic.Bool
			// This upstream will only finish generating after Switch has
			// flushed the first text delta to the client.
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Model string }
				if json.NewDecoder(r.Body).Decode(&req) != nil {
					t.Error("bad generation")
					return
				}
				switch req.Model {
				case model:
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, prefix)
					w.(http.Flusher).Flush()
					select {
					case <-seen:
					case <-time.After(3 * time.Second):
						t.Error("text withheld until generation ended")
					}
					io.WriteString(w, tc.tail)
				case config.ClaudeAutoModeReviewerPreset:
					if !tc.review || checked.Swap(true) {
						t.Error("unexpected reviewer call")
					}
					io.WriteString(w, flashReply(`{"first":{"decision":"allow"},"second":{"decision":"deny","reason":"policy_violation"}}`))
				default:
					t.Error("unexpected model")
				}
			}))
			defer up.Close()
			g, cl := noNativeTestGateway(t, up.URL, up.URL)
			cl.cfg.ModelAliases[alias] = model
			cl.cfg.AutoModeClassifierModel = config.ClaudeAutoModeReviewerPreset
			cl.cfg.AutoModeServerReview = true
			body := `{"stream":true,"model":"` + alias + `","max_tokens":128,` + flashOriginal[1:]
			r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer baseten-switch-local")
			r.Header.Set("Anthropic-Beta", "dangerous-tool-use-2026-09-03")
			w := &bundledWriter{ResponseRecorder: httptest.NewRecorder(), text: seen, checked: &checked}
			g.handleClient(cl, w, r)
			out := w.Body.String()
			if w.earlyTool || strings.Count(out, "early text") != 1 || checked.Load() != tc.review || strings.Contains(out, "\"id\":\"first\"") != tc.review {
				t.Fatal("lost text or exposed a tool before review")
			}
			if tc.bad {
				if !strings.Contains(out, "event: error") || strings.Contains(out, "message_stop") {
					t.Fatal("expected a terminal error without tools")
				}
			} else if tc.review {
				results := reviewedStreamOutcomes(t, w.Body.Bytes())
				if results["first"]["outcome"] != "not_flagged" || results["second"]["outcome"] != "flagged" {
					t.Fatal("lost streamed verdicts")
				}
			} else if !strings.Contains(out, "safeguard_results") {
				t.Fatal("missing terminal check")
			}
		})
	}
}

type bundledWriter struct {
	*httptest.ResponseRecorder
	text      chan struct{}
	checked   *atomic.Bool
	earlyTool bool
}

func (w *bundledWriter) Flush() {
	w.ResponseRecorder.Flush()
	if w.text != nil && strings.Contains(w.Body.String(), "early text") && strings.HasSuffix(w.Body.String(), "\n\n") {
		close(w.text)
		w.text = nil
	}
	if !w.checked.Load() && strings.Contains(w.Body.String(), "\"id\":\"first\"") {
		w.earlyTool = true
	}
}
