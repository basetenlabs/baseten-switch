package telemetry

import "slices"

// AutoModeReviewV1 belongs to the generation request. Only the reviewer model,
// ordered tool categories and fixed decisions are safe to persist. In
// particular, tool IDs, inputs and model-generated text are excluded.
type AutoModeReviewV1 struct {
	Model     string             `json:"model"`
	Decisions []ReviewDecisionV1 `json:"decisions"`
}

type ReviewDecisionV1 struct {
	Tool     string `json:"tool"`
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
}

// ValidReviewReason includes both classifier reasons and local Switch decisions.
func ValidReviewReason(reason string) bool {
	switch reason {
	case "missing_script", "insufficient_context", "dependency_pending", "prior_denial",
		"policy_violation", "destructive_action", "sensitive_data", "outside_scope",
		"security_risk", "reviewer_unavailable", "invalid_review", "retry_not_requested", "previous_denial", "pending_read":
		return true
	}
	return false
}

func (r *AutoModeReviewV1) valid() bool {
	if r == nil || r.Model != "zai-org/GLM-5.3-Flash" || len(r.Decisions) == 0 || len(r.Decisions) > 64 {
		return false
	}
	for _, d := range r.Decisions {
		if d.Tool != "Read" && d.Tool != "Bash" && d.Tool != "Other" {
			return false
		}
		switch d.Decision {
		case "allow":
			if d.Reason != "" {
				return false
			}
		case "deny":
			if !ValidReviewReason(d.Reason) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ValidatedCopy discards a malformed review as a unit, retaining the generation.
func (r *AutoModeReviewV1) ValidatedCopy() *AutoModeReviewV1 {
	if !r.valid() {
		return nil
	}
	return &AutoModeReviewV1{Model: r.Model, Decisions: slices.Clone(r.Decisions)}
}
