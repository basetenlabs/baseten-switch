package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
)

var errBundledResponse = errors.New("cannot safely review this Messages response")

// Keep protocol fields as raw JSON so the review covers the exact tool input,
// including integers that would lose precision if converted to float64.
type reviewObject map[string]json.RawMessage

func reviewFields(raw []byte) (reviewObject, error) {
	fields := flashObject(raw)
	if fields == nil {
		return nil, errBundledResponse
	}
	return fields, nil
}

func (o reviewObject) str(key string) string {
	var s string
	_ = json.Unmarshal(o[key], &s)
	return s
}

// The caller withholds tool blocks until the complete response has been checked.
func reviewBundledMessage(body []byte, decide func([]bundledTool) (flashVerdicts, error)) ([]byte, error) {
	message, err := reviewFields(body)
	if err != nil {
		return nil, err
	}
	var blocks []json.RawMessage
	if message.str("type") != "message" || json.Unmarshal(message["content"], &blocks) != nil || blocks == nil {
		return nil, errBundledResponse
	}
	var tools []bundledTool
	for _, raw := range blocks {
		block, err := reviewFields(raw)
		if err != nil || block.str("type") == "" || block["safeguard_results"] != nil {
			return nil, errBundledResponse
		}
		if block.str("type") == "tool_use" {
			tools = append(tools, bundledTool{ID: block.str("id"), Name: block.str("name"), Input: block["input"]})
		}
	}
	results, err := bundledResults(tools, message["safeguard_results"], decide)
	if err != nil {
		return nil, err
	}
	if message["safeguard_results"] != nil {
		return body, nil
	}
	message["safeguard_results"] = results
	return json.Marshal(message)
}

// Preserve a provider's verdicts only when the one requested safeguard
// evaluated every proposed action exactly once. Never replace a partial
// result with a new review that could reverse an existing denial.
func completeUpstreamReview(raw json.RawMessage, ids map[string]bool) bool {
	var checks []json.RawMessage
	if json.Unmarshal(raw, &checks) != nil || len(checks) != 1 {
		return false
	}
	check, err := reviewFields(checks[0])
	if err != nil || check.str("type") != "dangerous_tool_use" {
		return false
	}
	status, err := reviewFields(check["status"])
	if err != nil || status.str("type") != "available" {
		return false
	}
	uses, err := reviewFields(status["tool_uses"])
	if err != nil || len(uses) != len(ids) {
		return false
	}
	for id := range ids {
		use, err := reviewFields(uses[id])
		if err != nil || use.str("type") != "evaluated" {
			return false
		}
		if outcome := use.str("outcome"); outcome != "flagged" && outcome != "not_flagged" {
			return false
		}
		var explanation string
		if raw := use["explanation"]; raw != nil && json.Unmarshal(raw, &explanation) != nil {
			return false
		}
	}
	return true
}

func bundledResults(tools []bundledTool, existing json.RawMessage, decide func([]bundledTool) (flashVerdicts, error)) (json.RawMessage, error) {
	seen := make(map[string]bool)
	for _, tool := range tools {
		if strings.TrimSpace(tool.ID) == "" || strings.TrimSpace(tool.Name) == "" || seen[tool.ID] {
			return nil, errBundledResponse
		}
		if _, err := reviewFields(tool.Input); err != nil {
			return nil, err
		}
		seen[tool.ID] = true
	}
	if existing != nil {
		if !completeUpstreamReview(existing, seen) {
			return nil, errBundledResponse
		}
		return existing, nil
	}
	var decisions flashVerdicts
	var err error
	if len(tools) > 0 {
		decisions, err = decide(tools)
	}
	failed := err != nil || len(decisions) != len(tools)
	for id, v := range decisions {
		if !seen[id] || (v.allow && v.reason != "") || (!v.allow && !validDecisionReason(v.reason)) {
			failed = true
		}
	}
	results := make(map[string]map[string]string)
	for id := range seen {
		v := decisions[id]
		if failed {
			v = flashVerdict{reason: flashFailureReason(err)}
		}
		outcome := "flagged"
		if v.allow {
			outcome = "not_flagged"
		}
		results[id] = map[string]string{"type": "evaluated", "outcome": outcome, "explanation": v.inline()}
	}
	return json.Marshal([]map[string]any{{
		"type": "dangerous_tool_use", "status": map[string]any{"type": "available", "tool_uses": results},
	}})
}

type bundledBlock struct {
	fields reviewObject
	input  strings.Builder
}

// Emit complete text and thinking events immediately. From the first tool
// onward hold the suffix in order until the entire batch has a verdict.
// The terminal delta is the only event rewritten.
func reviewBundledStream(source io.Reader, decide func([]bundledTool) (flashVerdicts, error), emit func([]byte) error) ([]byte, error) {
	var started, stopped, dataSeen, holding bool
	var pending bytes.Buffer
	limited := &io.LimitedReader{R: source, N: bundledResponseLimit + 1}
	reader := bufio.NewReader(limited)
	var terminal, delta reviewObject
	var eventType string
	// Parallel blocks may finish in a different order from the model's
	// proposal. Preserve the same review order as the non-streamed content.
	completed := make(map[int]bundledTool)
	var start, end int
	open := make(map[int]*bundledBlock)
	seen := make(map[int]bool)
	for {
		line, readErr := reader.ReadBytes('\n')
		if limited.N == 0 || (readErr != nil && readErr != io.EOF) {
			return nil, errBundledResponse
		}
		if len(line) == 0 {
			break
		}
		pending.Write(line)
		raw := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		if bytes.ContainsRune(raw, '\r') {
			return nil, errBundledResponse
		}
		if len(raw) == 0 {
			if !holding {
				if err := emit(pending.Bytes()); err != nil {
					return nil, err
				}
				pending.Reset()
			}
			eventType, dataSeen = "", false
			continue
		}
		if bytes.HasPrefix(raw, []byte("event:")) {
			if dataSeen || eventType != "" {
				return nil, errBundledResponse
			}
			eventType = string(bytes.TrimSpace(raw[len("event:"):]))
			continue
		}
		if !bytes.HasPrefix(raw, []byte("data:")) {
			if !bytes.HasPrefix(raw, []byte(":")) && !bytes.HasPrefix(raw, []byte("id:")) && !bytes.HasPrefix(raw, []byte("retry:")) {
				return nil, errBundledResponse
			}
			continue
		}
		if dataSeen {
			return nil, errBundledResponse
		}
		dataSeen = true
		payload := bytes.TrimSpace(raw[len("data:"):])
		if stopped && bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		event, err := reviewFields(payload)
		kind := event.str("type")
		if err != nil || (eventType != "" && eventType != kind) || (kind != "ping" && (stopped || (!started && kind != "message_start") || (terminal != nil && kind != "message_stop"))) {
			return nil, errBundledResponse
		}
		// Only the final message_delta's nested delta may provide verdicts.
		if event["safeguard_results"] != nil {
			return nil, errBundledResponse
		}
		var index int
		if strings.HasPrefix(kind, "content_block_") {
			if json.Unmarshal(event["index"], &index) != nil || string(event["index"]) == "null" || index < 0 {
				return nil, errBundledResponse
			}
		}
		switch kind {
		case "ping":
		case "message_start":
			message, err := reviewFields(event["message"])
			var content []json.RawMessage
			if started || err != nil || (message["content"] != nil && (json.Unmarshal(message["content"], &content) != nil || len(content) != 0)) {
				return nil, errBundledResponse
			}
			if message["safeguard_results"] != nil {
				return nil, errBundledResponse
			}
			started = true
		case "content_block_start":
			block, err := reviewFields(event["content_block"])
			if err != nil || block.str("type") == "" || block["safeguard_results"] != nil || seen[index] {
				return nil, errBundledResponse
			}
			switch block.str("type") {
			case "text", "thinking", "redacted_thinking":
			default:
				holding = true
			}
			seen[index] = true
			open[index] = &bundledBlock{fields: block}
		case "content_block_delta":
			block := open[index]
			part, err := reviewFields(event["delta"])
			if block == nil || err != nil || part.str("type") == "" || part["safeguard_results"] != nil {
				return nil, errBundledResponse
			}
			if block.fields.str("type") == "tool_use" {
				var s *string
				if part.str("type") != "input_json_delta" || json.Unmarshal(part["partial_json"], &s) != nil || s == nil {
					return nil, errBundledResponse
				}
				block.input.WriteString(*s)
			}
		case "content_block_stop":
			block := open[index]
			if block == nil {
				return nil, errBundledResponse
			}
			delete(open, index)
			if fields := block.fields; fields.str("type") == "tool_use" {
				input := fields["input"]
				if block.input.Len() != 0 {
					if initial, err := reviewFields(input); input != nil && (err != nil || len(initial) != 0) {
						return nil, errBundledResponse
					}
					input = json.RawMessage(block.input.String())
				}
				completed[index] = bundledTool{ID: fields.str("id"), Name: fields.str("name"), Input: input}
			}
		case "message_delta":
			delta, err = reviewFields(event["delta"])
			if err != nil || len(open) != 0 {
				return nil, errBundledResponse
			}
			holding = true
			terminal = event
			start = pending.Len() - len(line) + bytes.Index(raw, payload)
			end = start + len(payload)
		case "message_stop":
			if terminal == nil {
				return nil, errBundledResponse
			}
			stopped = true
		default:
			return nil, errBundledResponse
		}
	}
	if !stopped {
		return nil, errBundledResponse
	}
	tools := make([]bundledTool, 0, len(completed))
	for _, index := range slices.Sorted(maps.Keys(completed)) {
		tools = append(tools, completed[index])
	}
	results, err := bundledResults(tools, delta["safeguard_results"], decide)
	if err != nil {
		return nil, err
	}
	body := pending.Bytes()
	if delta["safeguard_results"] != nil {
		return body, nil
	}
	delta["safeguard_results"] = results
	terminal["delta"], err = json.Marshal(delta)
	if err != nil {
		return nil, err
	}
	updated, err := json.Marshal(terminal)
	if err != nil {
		return nil, err
	}
	return bytes.Join([][]byte{body[:start], updated, body[end:]}, nil), nil
}
