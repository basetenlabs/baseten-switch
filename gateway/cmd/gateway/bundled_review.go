package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/basetenlabs/baseten-switch/gateway/internal/config"
	"github.com/basetenlabs/baseten-switch/gateway/internal/telemetry"
)

// Server review requires a separate opt-in, even for clients already using
// Flash for standalone checks. The resolved route is checked per request.
func bundledClient(c resolvedClientConfig) bool {
	return c.AutoModeServerReview &&
		c.AutoModeClassifierModel == config.ClaudeAutoModeReviewerPreset &&
		((c.Name == "claude-code" && !c.globalRoutingOff()) ||
			(c.Name == config.ClaudeDesktopClientName && c.NativeDisabled))
}

func (at *upstreamAttempt) enableBundledReview(h http.Header, body []byte) {
	if at.kind != "messages" || at.route != "baseten" || !at.normalizeAnthropicUsage ||
		at.translate || at.modelForCost != "zai-org/GLM-5.4" {
		return
	}
	var request struct {
		Safeguards []struct {
			Type string `json:"type"`
		} `json:"safeguards"`
	}
	if json.Unmarshal(body, &request) != nil || len(request.Safeguards) != 1 ||
		request.Safeguards[0].Type != "dangerous_tool_use" {
		return
	}
	for _, value := range h.Values("Anthropic-Beta") {
		for _, beta := range strings.Split(value, ",") {
			if strings.TrimSpace(beta) == "dangerous-tool-use-2026-09-03" {
				at.bundledRequest = body
				at.headers.Set("Accept-Encoding", "identity")
				return
			}
		}
	}
}

const bundledResponseLimit = 16 << 20

func (at *upstreamAttempt) bundledDecision(ctx context.Context) func([]bundledTool) (flashVerdicts, error) {
	return func(tools []bundledTool) (flashVerdicts, error) {
		decisions, err := evaluateBundledFlash(ctx, *at, at.bundledRequest, tools)
		at.recordBundledReview(tools, decisions, err)
		if err != nil {
			// These errors contain only fixed categories, never upstream text.
			log.Printf("server review blocked batch tools=%d reason=%s", len(tools), err)
		} else {
			allowed, restricted := 0, 0
			for _, v := range decisions {
				if v.allow {
					allowed++
				} else if switchRestriction(v.reason) {
					restricted++
				}
			}
			// A locally gated approval is not a denial from Flash.
			log.Printf("server review flash allowed=%d denied=%d switch_blocked=%d", allowed+restricted, len(tools)-allowed-restricted, restricted)
		}
		return decisions, err
	}
}

// Decode once before either relay. The original response body is closed by
// streamForward. The streaming relay consumes the decoded body incrementally.
func (at *upstreamAttempt) attachBundledReview(ctx context.Context, resp *http.Response) error {
	if len(at.bundledRequest) == 0 || resp.StatusCode != http.StatusOK {
		return nil
	}
	switch strings.ToLower(resp.Header.Get("Content-Encoding")) {
	case "gzip":
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return errBundledResponse
		}
		resp.Body = gz
	case "", "identity":
	default:
		return errBundledResponse
	}
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.Header.Del("ETag")
	resp.ContentLength = -1
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, bundledResponseLimit+1))
	if err != nil || len(b) > bundledResponseLimit {
		return errBundledResponse
	}
	out, err := reviewBundledMessage(b, at.bundledDecision(ctx))
	if err != nil || ctx.Err() != nil {
		return errBundledResponse
	}
	log.Print("server review completed stream=false")
	resp.ContentLength = int64(len(out))
	resp.Body = io.NopCloser(bytes.NewReader(out))
	return nil
}

// Keep only the tool category and validated verdict on the generation row.
// Tool IDs are used in memory to match the response, never for storage.
func (at *upstreamAttempt) recordBundledReview(tools []bundledTool, verdicts flashVerdicts, err error) {
	if len(tools) == 0 || len(tools) > 64 {
		return
	}
	review := &telemetry.AutoModeReviewV1{Model: config.ClaudeAutoModeReviewerPreset}
	for _, t := range tools {
		category := "Other"
		switch t.Name {
		case "Read", "Bash":
			category = t.Name
		}
		v := verdicts[t.ID]
		d := telemetry.ReviewDecisionV1{Tool: category, Decision: "deny"}
		switch {
		case err != nil:
			d.Reason = flashFailureReason(err)
		case v.allow:
			d.Decision = "allow"
		case validDecisionReason(v.reason):
			d.Reason = v.reason
		default:
			d.Reason = "invalid_review"
		}
		if d.Reason != "" {
			log.Printf("server review tool=%s decision=deny reason=%s", category, d.Reason)
		}
		review.Decisions = append(review.Decisions, d)
	}
	if at.telemetryRequest != nil {
		capture := *at.telemetryRequest
		capture.autoModeReview = review
		at.telemetryRequest = &capture
	}
}
