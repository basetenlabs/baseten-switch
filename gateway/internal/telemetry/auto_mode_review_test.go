package telemetry

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAutoModeReviewValidDecisions(t *testing.T) {
	review := &AutoModeReviewV1{Model: "zai-org/GLM-5.3-Flash",
		Decisions: []ReviewDecisionV1{{Tool: "Read", Decision: "allow"}},
	}
	for _, reason := range []string{
		"missing_script", "insufficient_context", "dependency_pending", "prior_denial",
		"policy_violation", "destructive_action", "sensitive_data", "outside_scope",
		"security_risk", "reviewer_unavailable", "invalid_review", "retry_not_requested", "previous_denial", "pending_read",
	} {
		review.Decisions = append(review.Decisions, ReviewDecisionV1{Tool: "Bash", Decision: "deny", Reason: reason})
	}
	for len(review.Decisions) < 64 {
		review.Decisions = append(review.Decisions, ReviewDecisionV1{Tool: "Other", Decision: "allow"})
	}
	copy := review.ValidatedCopy()
	if copy == nil || len(copy.Decisions) != 64 {
		t.Fatal("expected all known reasons and a full batch to be retained")
	}
	review.Decisions[0].Tool = "Bash"
	if copy.Decisions[0].Tool != "Read" {
		t.Fatal("copied review retained original decisions")
	}
	review.Decisions = append(review.Decisions, ReviewDecisionV1{Tool: "Other", Decision: "allow"})
	if review.ValidatedCopy() != nil {
		t.Fatal("oversized review was not dropped")
	}
}

func TestEventV1OmitsInvalidAutoModeReview(t *testing.T) {
	const model = "zai-org/GLM-5.3-Flash"
	allowed := ReviewDecisionV1{Tool: "Read", Decision: "allow"}
	event := validEventV1(time.Now().UTC())
	for _, bad := range []AutoModeReviewV1{
		{Model: "untrusted", Decisions: []ReviewDecisionV1{allowed}},
		{Model: model},
		{Model: model, Decisions: []ReviewDecisionV1{allowed, {Tool: "untrusted", Decision: "allow"}}},
		{Model: model, Decisions: []ReviewDecisionV1{{Tool: "Bash", Decision: "untrusted"}}},
		{Model: model, Decisions: []ReviewDecisionV1{{Tool: "Read", Decision: "allow", Reason: "prior_denial"}}},
		{Model: model, Decisions: []ReviewDecisionV1{{Tool: "Bash", Decision: "deny"}}},
		{Model: model, Decisions: []ReviewDecisionV1{{Tool: "Bash", Decision: "deny", Reason: "untrusted"}}},
	} {
		event.AutoModeReview = &bad
		if err := event.Validate(); err == nil || strings.Contains(err.Error(), "untrusted") || bad.ValidatedCopy() != nil {
			t.Fatal("unexpected review accepted or content included in validation error")
		}
		encoded, err := json.Marshal(event)
		if err != nil || strings.Contains(string(encoded), "auto_mode_review") {
			t.Fatal("invalid review surfaced on generation")
		}
	}
}

func TestEventV1KeepsGenerationWhenAutoModeReviewUnreadable(t *testing.T) {
	original := validEventV1(time.Now().UTC())
	body, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`null`, `"unknown"`, `{"model":[]}`, `{"model":"zai-org/GLM-5.3-Flash","decisions":[{"tool":"Bash","decision":"deny","reason":"unknown"}]}`} {
		var got EventV1
		if err := json.Unmarshal([]byte(`{"auto_mode_review":`+raw+`,`+string(body[1:])), &got); err != nil {
			t.Fatal(err)
		}
		if got.AutoModeReview != nil || got.EventID != original.EventID || got.Validate() != nil {
			t.Fatal("bad optional review should not invalidate its generation row")
		}
	}
}
