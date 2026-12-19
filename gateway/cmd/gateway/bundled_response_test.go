package gateway

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const bundledMessage = `{"type":"message","content":[{"type":"text","text":"Hi"},{"type":"tool_use","name":"Read","id":"first","input":{"offset":9007199254740993}},{"type":"tool_use","name":"Read","id":"second","input":{}}],"stop_reason":"tool_use"}`

func reviewBundledResponse(body []byte, sse bool, decide func([]bundledTool) (flashVerdicts, error)) ([]byte, error) {
	if !sse {
		return reviewBundledMessage(body, decide)
	}
	var out bytes.Buffer
	tail, err := reviewBundledStream(bytes.NewReader(body), decide, func(frame []byte) error { _, err := out.Write(frame); return err })
	if err != nil {
		return nil, err
	}
	out.Write(tail)
	return out.Bytes(), nil
}

func reviewOutcomes(t *testing.T, message []byte) map[string]map[string]string {
	t.Helper()
	var m struct {
		Results []struct {
			Type   string
			Status struct {
				Type  string
				Tools map[string]map[string]string `json:"tool_uses"`
			}
		} `json:"safeguard_results"`
	}
	if json.Unmarshal(message, &m) != nil || len(m.Results) != 1 || m.Results[0].Type != "dangerous_tool_use" || m.Results[0].Status.Type != "available" || m.Results[0].Status.Tools == nil {
		t.Fatal("expected one available review with a tool map")
	}
	for _, tool := range m.Results[0].Status.Tools {
		if tool["type"] != "evaluated" || tool["explanation"] == "" {
			t.Fatal("missing evaluation or explanation")
		}
	}
	return m.Results[0].Status.Tools
}

func TestBundledMessageReview(t *testing.T) {
	body, err := reviewBundledResponse([]byte(bundledMessage), false, func(tools []bundledTool) (flashVerdicts, error) {
		if len(tools) != 2 || tools[0].Name != "Read" || tools[0].ID != "first" || string(tools[0].Input) != `{"offset":9007199254740993}` {
			t.Fatal("reviewer received incorrect tool input")
		}
		return flashVerdicts{"first": {allow: true}, "second": {reason: "policy_violation"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	results := reviewOutcomes(t, body)
	if len(results) != 2 || results["first"]["outcome"] != "not_flagged" || results["second"]["outcome"] != "flagged" || strings.Contains(results["second"]["explanation"], "unavailable") {
		t.Fatal("did not distinguish allow from deny")
	}
	var original, updated map[string]json.RawMessage
	if json.Unmarshal([]byte(bundledMessage), &original) != nil || json.Unmarshal(body, &updated) != nil || !bytes.Equal(original["content"], updated["content"]) {
		t.Fatal("unexpected change to original message content")
	}
}

func TestBundledFailureBlocksAll(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result flashVerdicts
		err    error
	}{
		{"error", flashVerdicts{"first": {allow: true}, "second": {allow: true}}, errFlashUnavailable},
		{"missing", flashVerdicts{"first": {allow: true}}, nil},
		{"wrong_id", flashVerdicts{"first": {allow: true}, "third": {allow: true}}, nil},
		{"extra", flashVerdicts{"first": {allow: true}, "second": {allow: true}, "third": {allow: true}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := reviewBundledResponse([]byte(bundledMessage), false, func([]bundledTool) (flashVerdicts, error) { return tc.result, tc.err })
			if err != nil {
				t.Fatal(err)
			}
			results := reviewOutcomes(t, body)
			for _, id := range []string{"first", "second"} {
				if results[id]["outcome"] != "flagged" || !strings.Contains(results[id]["explanation"], (flashVerdict{reason: flashFailureReason(tc.err)}).explanation()) {
					t.Fatal("review failure did not explicitly block every action")
				}
			}
		})
	}
}

const bundledStreamStart = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"content\":[]}}\n\n"
const bundledStreamCalls = `event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"Read","id":"first","input":{}}}

data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Read","id":"second","input":{"path":"b"}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}

: keep-alive

data: {"type":"ping"}

data: {"type":"content_block_stop","index":1}

data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"a\"}"}}

data: {"type":"content_block_stop","index":0}

`
const bundledStreamEnd = `event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":12}}

event: message_stop
data: {"type":"message_stop"}

`

func reviewedStreamOutcomes(t *testing.T, out []byte) map[string]map[string]string {
	t.Helper()
	for line := range bytes.Lines(out) {
		var event struct {
			Type    string
			Delta   json.RawMessage
			Usage   json.RawMessage
			Results json.RawMessage `json:"safeguard_results"`
		}
		if json.Unmarshal(bytes.TrimPrefix(line, []byte("data: ")), &event) == nil && event.Type == "message_delta" {
			if event.Results != nil || string(event.Usage) != `{"output_tokens":12}` || !bytes.Contains(event.Delta, []byte(`"stop_reason":"tool_use"`)) {
				t.Fatal("changed unrelated fields in terminal event")
			}
			return reviewOutcomes(t, event.Delta)
		}
	}
	t.Fatal("missing message_delta")
	return nil
}

func TestBundledStreamParallel(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		prefix := strings.ReplaceAll(bundledStreamStart+bundledStreamCalls, "\n", newline)
		body := []byte(prefix + strings.ReplaceAll(bundledStreamEnd, "\n", newline))
		out, err := reviewBundledResponse(body, true, func(tools []bundledTool) (flashVerdicts, error) {
			if len(tools) != 2 || tools[0].ID != "first" || tools[1].ID != "second" {
				t.Fatal("review must follow content indices even when the second call finishes first")
			}
			inputs := map[string]string{}
			for _, tool := range tools {
				inputs[tool.ID] = string(tool.Input)
			}
			if len(tools) != 2 || inputs["first"] != `{"path":"a"}` || inputs["second"] != `{"path":"b"}` {
				t.Fatal("tool inputs not reconstructed by ID")
			}
			return flashVerdicts{"first": {reason: "dependency_pending"}, "second": {allow: true}}, nil
		})
		if err != nil || !bytes.HasPrefix(out, []byte(prefix)) || bytes.Count(out, []byte(newline)) != bytes.Count(body, []byte(newline)) {
			t.Fatal("stream framing changed or rejected", err)
		}
		results := reviewedStreamOutcomes(t, out)
		if results["first"]["outcome"] != "flagged" || results["second"]["outcome"] != "not_flagged" || !strings.Contains(results["first"]["explanation"], "A required tool result was still pending.") {
			t.Fatal("review decisions assigned to wrong tools")
		}
	}
}

func TestBundledEmpty(t *testing.T) {
	skip := func([]bundledTool) (flashVerdicts, error) { t.Fatal("unexpected review"); return nil, nil }
	for _, stream := range []bool{false, true} {
		body := []byte(`{"type":"message","content":[{"type":"text","text":"Hi"}]}`)
		if stream {
			body = []byte(bundledStreamStart + bundledStreamEnd)
		}
		out, err := reviewBundledResponse(body, stream, skip)
		if err != nil {
			t.Fatal(err)
		}
		if stream {
			if len(reviewedStreamOutcomes(t, out)) != 0 {
				t.Fatal("unexpected tools")
			}
		} else if len(reviewOutcomes(t, out)) != 0 {
			t.Fatal("unexpected tools")
		}
	}
}

func TestBundledUpstreamResults(t *testing.T) {
	const denied = `{"type":"evaluated","outcome":"flagged","explanation":"Blocked"}`
	const allowed = `{"type":"evaluated","outcome":"not_flagged"}`
	const both = `"first":` + denied + `,"second":` + allowed
	wrap := func(entries string) string {
		return `[{"type":"dangerous_tool_use","status":{"type":"available","tool_uses":{` + entries + `}}}]`
	}
	skip := func([]bundledTool) (flashVerdicts, error) { t.Fatal("replaced an upstream check"); return nil, nil }
	valid := wrap(both)
	for _, format := range []struct {
		name, body string
		stream     bool
	}{
		{"json", bundledMessage, false},
		{"sse", bundledStreamStart + bundledStreamCalls + bundledStreamEnd, true},
	} {
		t.Run(format.name, func(t *testing.T) {
			withResults := func(results string) string {
				return strings.Replace(format.body, `"stop_reason"`, `"safeguard_results":`+results+`,"stop_reason"`, 1)
			}
			existing := withResults(valid)
			out, err := reviewBundledResponse([]byte(existing), format.stream, skip)
			if err != nil || string(out) != existing {
				t.Fatal("modified a complete upstream review")
			}
			for _, tc := range []struct{ name, results string }{
				{"null", `null`},
				{"empty", `[]`},
				{"wrong_shape", `{}`},
				{"wrong_check", strings.Replace(valid, "dangerous_tool_use", "other", 1)},
				{"unavailable", strings.Replace(valid, "available", "unavailable", 1)},
				{"missing_id", wrap(`"first":` + denied)},
				{"wrong_id", wrap(`"first":` + denied + `,"other":` + allowed)},
				{"extra_id", wrap(both + `,"extra":` + allowed)},
				{"duplicate_id", wrap(both + `,"first":` + allowed)},
				{"duplicate_outcome", strings.Replace(valid, `"flagged"`, `"flagged","outcome":"not_flagged"`, 1)},
				{"unknown_outcome", strings.Replace(valid, `"flagged"`, `"unknown"`, 1)},
				{"unevaluated", strings.Replace(valid, `"evaluated"`, `"skipped"`, 1)},
				{"bad_explanation", strings.Replace(valid, `"Blocked"`, `{}`, 1)},
				{"extra_check", strings.TrimSuffix(valid, "]") + `,{}]`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					out, err := reviewBundledResponse([]byte(withResults(tc.results)), format.stream, skip)
					if err == nil || len(out) != 0 {
						t.Fatal("relayed tool calls without unambiguous upstream decisions")
					}
				})
			}
			duplicate := strings.Replace(existing, `"id":"second"`, `"id":"first"`, 1)
			if out, err := reviewBundledResponse([]byte(duplicate), format.stream, skip); err == nil || len(out) != 0 {
				t.Fatal("upstream check bypassed duplicate tool ID validation")
			}
		})
	}
}

func TestBundledMalformed(t *testing.T) {
	stream := bundledStreamStart + bundledStreamCalls + bundledStreamEnd
	for _, tc := range []struct {
		name, body string
		sse        bool
	}{
		{"duplicate_tool_id", strings.Replace(bundledMessage, `"second"`, `"first"`, 1), false},
		{"duplicate_field", strings.Replace(bundledMessage, `"id"`, `"id":"other","id"`, 1), false},
		{"truncated", bundledStreamStart + bundledStreamCalls, true},
		{"missing_delta", bundledStreamStart + bundledStreamCalls + "data: {\"type\":\"message_stop\"}\n\n", true},
		{"bad_fragment", strings.Replace(stream, `\"a\"}`, `\"a\"`, 1), true},
		{"ambiguous_stream", strings.Replace(stream, `"index":1`, `"index":0`, 1), true},
		{"wrong_event", strings.Replace(stream, "event: message_delta", "event: message_stop", 1), true},
		{"early_result", strings.Replace(stream, `"content":[]`, `"content":[],"safeguard_results":[]`, 1), true},
		{"misplaced_result", strings.Replace(stream, `"type":"message_delta"`, `"type":"message_delta","safeguard_results":[]`, 1), true},
		{"block_result", strings.Replace(stream, `"name":"Read"`, `"name":"Read","safeguard_results":[]`, 1), true},
		{"block_delta_result", strings.Replace(stream, `"type":"input_json_delta"`, `"type":"input_json_delta","safeguard_results":[]`, 1), true},
		{"ping_result", strings.Replace(stream, `"type":"ping"`, `"type":"ping","safeguard_results":[]`, 1), true},
		{"late_tool", stream + bundledStreamCalls, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if out, err := reviewBundledResponse([]byte(tc.body), tc.sse, func([]bundledTool) (flashVerdicts, error) {
				t.Fatal("malformed response sent for review")
				return nil, nil
			}); err == nil || len(out) > 0 {
				t.Fatal("unsafe response accepted")
			}
		})
	}
}
