// Package routekit provides a deterministic, bounded two-level routing engine.
// It owns no credentials, HTTP transport, authorization or billing. Callers must
// complete native authorization before Begin, and dispatch exactly once per Next.
package routekit

import (
	"errors"
	"time"
)

type ChannelMode string
type ModelMode string

const (
	Sequential    ChannelMode = "sequential"
	Weighted      ChannelMode = "weighted"
	ModelPriority ChannelMode = "model_priority"
	Rotate        ModelMode   = "rotate"
	Priority      ModelMode   = "priority"
)

var (
	ErrUnmanaged       = errors.New("request has no enhanced line binding")
	ErrUnauthorized    = errors.New("entry model is not authorized")
	ErrLineMissing     = errors.New("bound line is missing or disabled")
	ErrModelMissing    = errors.New("entry model is not configured in bound line")
	ErrExhausted       = errors.New("all configured routes are exhausted")
	ErrTotalBudget     = errors.New("total attempt budget exhausted")
	ErrInFlight        = errors.New("previous attempt has not been recorded")
	ErrFinished        = errors.New("routing session is finished")
	ErrResponseWritten = errors.New("response already written; retry prohibited")
	ErrStaleAttempt    = errors.New("result does not match the active attempt")
)

type Config struct {
	Lines    []Line   `json:"lines"`
	Bindings Bindings `json:"bindings"`
}

type Bindings struct {
	Global string            `json:"global,omitempty"`
	Groups map[string]string `json:"groups,omitempty"`
	Tokens map[string]string `json:"tokens,omitempty"`
}

type Line struct {
	ID               string   `json:"id"`
	Version          int64    `json:"version"`
	Enabled          bool     `json:"enabled"`
	Pools            []Pool   `json:"pools"`
	Fallbacks        []string `json:"fallbacks,omitempty"`
	Budget           Budget   `json:"budget"`
	SkipFailedModels bool     `json:"skip_failed_models,omitempty"`
}

type CandidateRef struct {
	ChannelID int    `json:"channel_id"`
	Model     string `json:"model"`
}
type MixMember struct {
	CandidateRef
	Weight int           `json:"weight"`
	Backup *CandidateRef `json:"backup,omitempty"`
}
type MixGroup struct {
	AfterSingles int         `json:"after_singles,omitempty"`
	ID           string      `json:"id"`
	Weight       int         `json:"weight"`
	Members      []MixMember `json:"members"`
}
type MixSingle struct {
	CandidateRef
	Weight int `json:"weight"`
}

type Pool struct {
	MixOrdered *bool       `json:"mix_ordered,omitempty"`
	MixGroups  []MixGroup  `json:"mix_groups,omitempty"`
	MixSingles []MixSingle `json:"mix_singles,omitempty"`
	Alias      string      `json:"alias"`
	Mode       ChannelMode `json:"mode"`
	Channels   []Channel   `json:"channels"`
}

type Channel struct {
	ID        int       `json:"id"`
	Enabled   bool      `json:"enabled"`
	Priority  int       `json:"priority"`
	Weight    int       `json:"weight"`
	ModelMode ModelMode `json:"model_mode"`
	Models    []Model   `json:"models"`
}

type Model struct {
	MixPosition int    `json:"mix_position,omitempty"`
	MaxInflight int    `json:"max_inflight,omitempty"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	// Position is one-based within the alias across all channels. Zero appends
	// the model after explicitly positioned candidates in configuration order.
	Position int `json:"position,omitempty"`
}

// Budget counts actual dispatch permits, including the first attempt. Candidate,
// Channel and Total are taken from the original line and never reset by fallback.
// A fallback line may set its own Line limit. Zero values use the documented defaults.
type Budget struct {
	Candidate int   `json:"candidate"`
	Channel   int   `json:"channel"`
	Line      int   `json:"line"`
	Total     int   `json:"total"`
	TimeoutMS int64 `json:"timeout_ms"`
}

func DefaultBudget() Budget {
	return Budget{Candidate: 2, Channel: 3, Line: 4, Total: 6, TimeoutMS: 120000}
}

func (b Budget) WithDefaults() Budget {
	d := DefaultBudget()
	if b.Candidate > 0 {
		d.Candidate = b.Candidate
	}
	if b.Channel > 0 {
		d.Channel = b.Channel
	}
	if b.Line > 0 {
		d.Line = b.Line
	}
	if b.Total > 0 {
		d.Total = b.Total
	}
	if b.TimeoutMS > 0 {
		d.TimeoutMS = b.TimeoutMS
	}
	return d
}

type Request struct {
	TokenID string `json:"token_id,omitempty"`
	Group   string `json:"group,omitempty"`
	Alias   string `json:"alias"`
	// Authorized means the native gateway has validated this entry model and
	// current effective group. The routing library never grants model access.
	Authorized bool `json:"-"`
}

type Target struct {
	MixGroup         string      `json:"mix_group,omitempty"`
	MaxInflight      int         `json:"max_inflight,omitempty"`
	LineID           string      `json:"line_id"`
	LineVersion      int64       `json:"line_version"`
	Alias            string      `json:"alias"`
	ChannelID        int         `json:"channel_id"`
	Model            string      `json:"model"`
	Priority         int         `json:"priority"`
	Mode             ChannelMode `json:"mode"`
	Attempt          int         `json:"attempt"`
	CandidateAttempt int         `json:"candidate_attempt"`
	ChannelAttempt   int         `json:"channel_attempt"`
	LineAttempt      int         `json:"line_attempt"`
	FirstAssignment  bool        `json:"first_assignment"`
}

// Eligibility is called again immediately before each dispatch permit. It must
// check live native channel/model/credential restrictions and caller group access.
// It must be quick and must not call back into the same Session.
type Eligibility func(Target) bool

type Result struct {
	// Attempt is the permit returned by Next. Zero accepts the current permit.
	Attempt         int  `json:"attempt,omitempty"`
	Success         bool `json:"success"`
	Retryable       bool `json:"retryable"`
	ResponseWritten bool `json:"response_written"`
	// NextChannel bypasses the remaining models in this channel for this line.
	NextChannel bool `json:"next_channel"`
	// NextModel skips retries of the current model, but can try sibling models.
	NextModel bool `json:"next_model"`
}

type Metadata struct {
	BindingSource string    `json:"binding_source"`
	BoundLine     string    `json:"bound_line"`
	BoundVersion  int64     `json:"bound_version"`
	Alias         string    `json:"alias"`
	Group         string    `json:"group"`
	Budget        Budget    `json:"budget"`
	StartedAt     time.Time `json:"started_at"`
	Deadline      time.Time `json:"deadline"`
}

type Counts struct {
	Total      int            `json:"total"`
	Failures   int            `json:"failures"`
	Candidates map[string]int `json:"candidates"`
	Channels   map[int]int    `json:"channels"`
	Lines      map[string]int `json:"lines"`
}

// CandidateKey is stable across line versions and fallback line references.
func CandidateKey(channelID int, model string) string {
	return key(channelID, model)
}
