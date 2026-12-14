package linemanager

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"local/newapi/routekit"
)

// ModelFailureMessage formats the client-facing diagnosis without exposing channel
// names, internal model mappings or raw errors from the route store. detail is
// the protocol's public error message, or empty for an internal selection error.
func ModelFailureMessage(c *gin.Context, alias string, cause error, detail string) string {
	switch {
	case errors.Is(cause, routekit.ErrLineMissing):
		detail = i18n.T(c, i18n.MsgRelayLineMissing)
	case errors.Is(cause, routekit.ErrModelMissing):
		detail = i18n.T(c, i18n.MsgRelayModelMissing)
	case errors.Is(cause, routekit.ErrExhausted):
		detail = i18n.T(c, i18n.MsgRelayRoutesExhausted)
	case errors.Is(cause, routekit.ErrTotalBudget):
		detail = i18n.T(c, i18n.MsgRelayAttemptLimit)
	case detail == "":
		detail = i18n.T(c, i18n.MsgRelaySelectionUnavailable)
	}
	parts := []string{i18n.T(c, i18n.MsgRelayModelFailure, map[string]any{"Model": boundedIdentifier(alias), "Reason": detail})}
	r := RequestOf(c)
	if r == nil || len(r.Attempts) == 0 {
		return parts[0]
	}
	last := r.Attempts[len(r.Attempts)-1]
	parts = append(parts, i18n.T(c, i18n.MsgRelayAttemptsMade, map[string]any{"Count": len(r.Attempts)}))
	switch {
	case last.UpstreamStatus >= 400:
		parts = append(parts, i18n.T(c, i18n.MsgRelayLastHTTP, map[string]any{"Status": last.UpstreamStatus}))
	case last.QualityReason == "output_tokens_below_minimum":
		parts = append(parts, i18n.T(c, i18n.MsgRelayShortReply, map[string]any{"Tokens": last.OutputTokens}))
	case last.QualityReason == "empty_response":
		parts = append(parts, i18n.T(c, i18n.MsgRelayEmptyReply))
	case last.UpstreamStatus == 0 && last.ErrorCode == string(types.ErrorCodeDoRequestFailed) && last.QualityReason != "cancelled":
		parts = append(parts, i18n.T(c, i18n.MsgRelayNoHTTP))
	}
	return strings.Join(parts, " ")
}
