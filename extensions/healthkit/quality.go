package healthkit

// Assess does not save text or infer semantic quality. The adapter must identify
// actual visible text and complete protocol results (not heartbeats, roles,
// reasoning-only fragments, or unfinished tool arguments).
func Assess(rule QualityRule, e Evidence) Assessment {
	if e.Cancelled {
		return Assessment{Outcome: Cancelled, Primary: "cancelled"}
	}
	// A shared deadline may leave an incomplete reply and missing usage.
	// Neither is a model-quality sample, including under a strict usage rule.
	if e.Attribution == "line_deadline" {
		return Assessment{Outcome: Unknown, Primary: "line_deadline"}
	}
	if e.Error != "" && e.Attribution == "caller" {
		return Assessment{Outcome: CallerError, Primary: "caller_error"}
	}
	reasons := []string{}
	unknown := !e.Completed || e.ObservationIncomplete
	if e.Error != "" {
		if e.Attribution == "upstream" {
			reasons = append(reasons, "upstream_error")
		} else {
			unknown = true
		}
	}
	valid := e.TextPresent || (!rule.RequireText && e.ProtocolValid)
	if e.Completed && !e.ObservationIncomplete && rule.EmptyIsFailure && !valid {
		reasons = append(reasons, "empty_response")
	}
	if rule.MinOutputTokens > 0 || rule.MaxOutputTokens > 0 {
		trusted := e.OutputTokens != nil && *e.OutputTokens >= 0 && (e.UsageSource == "upstream" || (e.UsageSource == "estimated" && rule.AllowEstimatedTokens))
		if !trusted {
			if rule.UnknownUsage == "fail" {
				reasons = append(reasons, "usage_unknown")
			} else {
				unknown = true
			}
		} else {
			if *e.OutputTokens < rule.MinOutputTokens {
				reasons = append(reasons, "output_tokens_below_minimum")
			}
			if rule.MaxOutputTokens > 0 && *e.OutputTokens > rule.MaxOutputTokens {
				reasons = append(reasons, "output_tokens_above_maximum")
			}
		}
	}
	if rule.MaxFirstTextMS > 0 && e.FirstTextMS != nil && *e.FirstTextMS > rule.MaxFirstTextMS {
		reasons = append(reasons, "first_text_too_slow")
	}
	if len(reasons) > 0 {
		return Assessment{Outcome: Failure, Primary: reasons[0], Reasons: reasons}
	}
	if unknown {
		return Assessment{Outcome: Unknown, Primary: "insufficient_evidence"}
	}
	return Assessment{Outcome: Success}
}
