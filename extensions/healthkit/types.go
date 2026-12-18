// Package healthkit implements quality classification and process-local health
// state. A persistent/distributed caller must transactionally serialize changes
// and the returned events; this library alone does not coordinate replicas.
package healthkit

import (
	"errors"
	"time"
)

type Outcome string

const (
	Success     Outcome = "success"
	Failure     Outcome = "failure"
	Unknown     Outcome = "unknown"
	Cancelled   Outcome = "cancelled"
	CallerError Outcome = "caller_error"
)

type Phase string

const (
	Available     Phase = "available"
	Deprioritized Phase = "deprioritized"
	Disabled      Phase = "disabled"
	Forced        Phase = "forced"
)
const (
	SuccessBelow   = "success_below"
	FailureAtLeast = "failure_at_least"
)

var (
	ErrStaleEpoch  = errors.New("health sample belongs to an older state epoch")
	ErrProbeBudget = errors.New("recovery round attempt budget exhausted")
	ErrCooldown    = errors.New("recovery cooldown has not elapsed")
)

type Rule struct {
	Version           int64   `json:"version"`
	WindowSeconds     int     `json:"window_seconds"`
	MaxSamples        int     `json:"max_samples"`
	MinSamples        int     `json:"min_samples"`
	Comparison        string  `json:"comparison"`
	Threshold         float64 `json:"threshold"`
	InstantFailure    bool    `json:"instant_failure"`
	Action            string  `json:"action"`
	CooldownSeconds   int     `json:"cooldown_seconds"`
	RecoveryAttempts  int     `json:"recovery_attempts"`
	RecoverySuccesses int     `json:"recovery_successes"`
	Consecutive       bool    `json:"consecutive"`
}

func DefaultRule() Rule {
	return Rule{Version: 1, WindowSeconds: 600, MaxSamples: 100, MinSamples: 20, Comparison: SuccessBelow, Threshold: .8, Action: "disable", CooldownSeconds: 60, RecoveryAttempts: 3, RecoverySuccesses: 2, Consecutive: true}
}

type QualityRule struct {
	MaxFirstTextMS       int64  `json:"max_first_text_ms"`
	MinOutputTokens      int64  `json:"min_output_tokens"`
	MaxOutputTokens      int64  `json:"max_output_tokens"`
	AllowEstimatedTokens bool   `json:"allow_estimated_tokens"`
	UnknownUsage         string `json:"unknown_usage"` // observe or fail
	RequireText          bool   `json:"require_text"`
	EmptyIsFailure       bool   `json:"empty_is_failure"`
}
type Evidence struct {
	FirstTextMS           *int64 `json:"first_text_ms,omitempty"`
	ObservationIncomplete bool   `json:"observation_incomplete"`
	Completed             bool   `json:"completed"`
	TextPresent           bool   `json:"text_present"`
	ProtocolValid         bool   `json:"protocol_valid"` // complete valid tool/structured result
	OutputTokens          *int64 `json:"output_tokens"`
	InputTokens           *int64 `json:"input_tokens"`
	UsageSource           string `json:"usage_source"` // upstream, estimated, unknown
	Error                 string `json:"error"`
	Attribution           string `json:"attribution"` // upstream, caller, line_deadline, unknown
	Cancelled             bool   `json:"cancelled"`
}
type Assessment struct {
	Outcome Outcome  `json:"outcome"`
	Primary string   `json:"primary"`
	Reasons []string `json:"reasons"`
}

// Sample is the FINAL aggregate for one logical request and this entity. Caller
// must aggregate retries (a later success can rescue that entity) before Observe.
// Independent entities may receive different outcomes for the same RequestID.
type Sample struct {
	RequestID string    `json:"request_id"`
	Epoch     uint64    `json:"epoch"`
	At        time.Time `json:"at"`
	Outcome   Outcome   `json:"outcome"`
}
type RecoveryState struct {
	CoverageMode string                         `json:"coverage_mode,omitempty"`
	Requirements map[string]RecoveryRequirement `json:"requirements,omitempty"`
	RoundID      string                         `json:"round_id"`
	Attempts     int                            `json:"attempts"`
	Successes    int                            `json:"successes"`
	Streak       int                            `json:"streak"`
	Seen         map[string]bool                `json:"seen"`
	Targets      map[string]*RecoveryState      `json:"targets,omitempty"`
}

// RecoveryRequirement describes an independently assessed candidate. Group mode
// requires one passing candidate in every group; all mode requires every target.
type RecoveryRequirement struct {
	Group       string `json:"group"`
	Attempts    int    `json:"attempts"`
	Successes   int    `json:"successes"`
	Consecutive bool   `json:"consecutive"`
}
type State struct {
	Key               string               `json:"key"`
	Rule              Rule                 `json:"rule"`
	Epoch             uint64               `json:"epoch"`
	Phase             Phase                `json:"phase"`
	Since             time.Time            `json:"since"`
	UpdatedAt         time.Time            `json:"updated_at"`
	ForcedUntil       time.Time            `json:"forced_until"` // zero while forced means indefinite
	Complete          bool                 `json:"complete"`
	Manual            bool                 `json:"manual"`
	Samples           []Sample             `json:"samples"`
	Seen              map[string]time.Time `json:"seen"`
	Successes         int                  `json:"successes"`
	Failures          int                  `json:"failures"`
	Excluded          int                  `json:"excluded"`
	ExcludedByOutcome map[Outcome]int      `json:"excluded_by_outcome"`
	Recovery          RecoveryState        `json:"recovery"`
}

func (s State) ValidSamples() int { return s.Successes + s.Failures }
func (s State) SuccessRate() float64 {
	if s.ValidSamples() == 0 {
		return 0
	}
	return float64(s.Successes) / float64(s.ValidSamples())
}

type Event struct {
	Key          string    `json:"key"`
	Kind         string    `json:"kind"`
	Before       Phase     `json:"before"`
	After        Phase     `json:"after"`
	Epoch        uint64    `json:"epoch"`
	At           time.Time `json:"at"`
	Reason       string    `json:"reason"`
	Successes    int       `json:"successes"`
	Failures     int       `json:"failures"`
	ValidSamples int       `json:"valid_samples"`
	Rule         Rule      `json:"rule"`
}
type Probe struct {
	AllowManualRecovery bool                           `json:"-"`
	CoverageMode        string                         `json:"coverage_mode,omitempty"`
	Requirements        map[string]RecoveryRequirement `json:"requirements,omitempty"`
	RoundID             string                         `json:"round_id"`
	RequestID           string                         `json:"request_id"`
	Epoch               uint64                         `json:"epoch"`
	At                  time.Time                      `json:"at"`
	Outcome             Outcome                        `json:"outcome"`
	CoverageTarget      string                         `json:"coverage_target,omitempty"`
	CoverageTargets     []string                       `json:"coverage_targets,omitempty"`
	BypassCooldown      bool                           `json:"bypass_cooldown,omitempty"`
}
