package gateway

import (
	"bytes"
	"encoding/json"
	"strings"
)

// The history can only restrict a new approval. A user turn after a failed
// check permits a new assessment, never execution without an actual verdict.
func constrainFlashRetries(messages []json.RawMessage, tools []bundledTool, verdicts flashVerdicts) {
	type block struct {
		Type      string
		ID        string
		Name      string
		Text      string
		Input     json.RawMessage
		ToolUseID string `json:"tool_use_id"`
		IsError   bool   `json:"is_error"`
		Content   json.RawMessage
	}
	reads := make(map[string]bool)
	for _, t := range tools {
		if t.Name != "Read" {
			continue
		}
		if file, _ := readTarget(t.Input); file != "" {
			reads[file] = false
		}
	}
	calls := make(map[string]bundledTool)
	priorReads := make(map[string]string)
	failed := make(map[retryAction]bool)
	denied := make(map[retryAction]bool)
	for _, raw := range messages {
		var m struct {
			Role    string
			Content json.RawMessage
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		var blocks []block
		if json.Unmarshal(m.Content, &blocks) != nil {
			var text string
			if m.Role == "user" && json.Unmarshal(m.Content, &text) == nil && userTurnText(text) {
				clear(failed)
			}
			continue
		}
		if m.Role == "assistant" {
			// Only the latest read-only tool turn can establish prior contents.
			// Another tool could have changed the file since it was read.
			var newTurn, mixed bool
			for _, b := range blocks {
				if b.Type != "tool_use" || b.ID == "" {
					continue
				}
				calls[b.ID] = bundledTool{ID: b.ID, Name: b.Name, Input: b.Input}
				if len(reads) == 0 {
					continue
				}
				if !newTurn {
					clear(priorReads)
					for file := range reads {
						reads[file] = false
					}
					newTurn = true
				}
				if b.Name != "Read" {
					mixed = true
					continue
				}
				file, full := readTarget(b.Input)
				if _, wanted := reads[file]; wanted && full {
					priorReads[b.ID] = file
				}
			}
			if mixed {
				clear(priorReads)
			}
			continue
		}
		if m.Role != "user" {
			continue
		}
		// A tool result is also sent with role user. Neither its content
		// nor adjacent client reminders constitute a new user turn.
		var hasResult, hasText bool
		for _, b := range blocks {
			if b.Type == "text" && userTurnText(b.Text) {
				hasText = true
			}
			if b.Type != "tool_result" {
				continue
			}
			hasResult = true
			if file, ok := priorReads[b.ToolUseID]; ok {
				reads[file] = !b.IsError && strings.TrimSpace(resultText(b.Content)) != ""
				delete(priorReads, b.ToolUseID)
			}
			call, ok := calls[b.ToolUseID]
			if !ok || !b.IsError {
				continue
			}
			action := retryKey(call.Name, call.Input)
			text := resultText(b.Content)
			switch {
			case strings.Contains(text, reviewDeniedPrefix), strings.Contains(text, reviewFailurePrefix+previousDenialText):
				denied[action] = true
			case strings.Contains(text, reviewFailurePrefix+unavailableText),
				strings.Contains(text, reviewFailurePrefix+invalidReviewText),
				strings.Contains(text, reviewFailurePrefix+retryRequiresRequestText):
				failed[action] = true
			}
		}
		if hasText && !hasResult {
			clear(failed)
		}
	}
	if len(denied) == 0 && len(failed) == 0 && len(reads) == 0 {
		return
	}
	for _, t := range tools {
		if !verdicts[t.ID].allow {
			continue
		}
		action := retryKey(t.Name, t.Input)
		switch {
		case denied[action]:
			verdicts[t.ID] = flashVerdict{reason: "previous_denial"}
		case failed[action]:
			verdicts[t.ID] = flashVerdict{reason: "retry_not_requested"}
		case t.Name == "Bash" && len(reads) > 0 && runsPendingRead(action.input, reads):
			verdicts[t.ID] = flashVerdict{reason: "pending_read"}
		}
	}
}

func userTurnText(s string) bool {
	text := strings.TrimSpace(s)
	return text != "" && !strings.HasPrefix(text, "<system-reminder>")
}

func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct{ Type, Text string }
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var joined strings.Builder
	for _, part := range parts {
		if part.Type == "text" {
			joined.WriteString(part.Text)
		}
	}
	return joined.String()
}

type retryAction struct{ name, input string }

// A new call ID or a different description does not change a Bash command.
// For other tools compare the full input independently of JSON key order.
func retryKey(name string, raw json.RawMessage) retryAction {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var input map[string]any
	if dec.Decode(&input) != nil {
		return retryAction{name, string(raw)}
	}
	if command, ok := input["command"].(string); name == "Bash" && ok {
		return retryAction{name, strings.TrimSpace(command)}
	}
	normalized, _ := json.Marshal(input)
	return retryAction{name, string(normalized)}
}
