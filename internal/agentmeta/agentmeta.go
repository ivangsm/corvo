// Package agentmeta declares the agent parameters clients report to Corvo, along
// with their provenance classification and execution mode normalization.
//
// Every field of AgentParameters is client-declared metadata: it records model,
// reasoning configuration, sampling, harness, client, and run identity supplied by the
// agent or harness. The package deliberately has no field for hidden chain-of-thought
// content; reasoning fields describe configuration or effort only.
//
// Server-verified facts (authenticated principal, token, organization, workspace,
// project, timestamps, sequence) are separate from these declared parameters and must
// be recorded with ProvenanceServerVerified.
package agentmeta

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Provenance classifies who vouches for a piece of metadata.
type Provenance string

const (
	// ProvenanceServerVerified marks values assigned by the server from an
	// authenticated principal, credentials, or authoritative server state.
	ProvenanceServerVerified Provenance = "server_verified"
	// ProvenanceClientDeclared marks values reported by the client or harness that
	// the server records but cannot independently verify.
	ProvenanceClientDeclared Provenance = "client_declared"
)

// Valid reports whether p is one of the two recognized provenance classes.
func (p Provenance) Valid() bool {
	return p == ProvenanceServerVerified || p == ProvenanceClientDeclared
}

// ExecutionMode is the agent execution mode declared by the client or harness.
type ExecutionMode string

const (
	// ModeInteractive covers manual, default, and confirm-style execution where the
	// agent is not fully autonomous.
	ModeInteractive ExecutionMode = "interactive"
	// ModeAuto is an autonomous mode.
	ModeAuto ExecutionMode = "auto"
	// ModeTurbo is an autonomous mode.
	ModeTurbo ExecutionMode = "turbo"
	// ModeUnknown covers missing or unrecognized modes.
	ModeUnknown ExecutionMode = "unknown"
)

// NormalizeExecutionMode canonicalizes raw mode text by trimming whitespace and
// lowercasing it. "auto" and "turbo" map to their modes; "interactive", "manual",
// "default", "confirm", and "confirmable" map to ModeInteractive; empty and
// unrecognized values map to ModeUnknown.
func NormalizeExecutionMode(raw string) ExecutionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto":
		return ModeAuto
	case "turbo":
		return ModeTurbo
	case "interactive", "manual", "default", "confirm", "confirmable":
		return ModeInteractive
	default:
		return ModeUnknown
	}
}

// IsAutonomous reports whether mode is an autonomous execution mode. Only ModeAuto
// and ModeTurbo are autonomous. ModeUnknown is deliberately not autonomous: Corvo
// treats an unknown or unrecognized mode fail-safe, as a mode where confirmation may
// be requested for destructive actions rather than allowing them to proceed
// unconfirmed.
func IsAutonomous(mode ExecutionMode) bool {
	return mode == ModeAuto || mode == ModeTurbo
}

// Limits enforced by Validate. Lengths are counted in Unicode code points.
const (
	MaxFieldLength         = 128
	MaxMetadataEntries     = 64
	MaxMetadataKeyLength   = 128
	MaxMetadataValueLength = 512
)

// AgentParameters is the snapshot of agent-declared parameters in effect for a run.
// All fields are client-declared metadata; the server stores them immutably per
// snapshot rather than joining historical actions to a mutable profile.
type AgentParameters struct {
	Provider         string            `json:"provider"`
	Model            string            `json:"model"`
	ModelVersion     string            `json:"model_version,omitempty"`
	ReasoningMode    string            `json:"reasoning_mode,omitempty"`
	ReasoningEffort  string            `json:"reasoning_effort,omitempty"`
	Temperature      *float64          `json:"temperature,omitempty"`
	TopP             *float64          `json:"top_p,omitempty"`
	Harness          string            `json:"harness,omitempty"`
	HarnessVersion   string            `json:"harness_version,omitempty"`
	ClientVersion    string            `json:"client_version,omitempty"`
	PromptTemplateID string            `json:"prompt_template_id,omitempty"`
	SessionID        string            `json:"session_id,omitempty"`
	RunID            string            `json:"run_id,omitempty"`
	ExecutionMode    ExecutionMode     `json:"execution_mode,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// Normalize returns a normalized deep copy of p. String fields are trimmed of
// surrounding whitespace, ExecutionMode is canonicalized with
// NormalizeExecutionMode, and Temperature, TopP, and Metadata are cloned so the
// receiver and returned value never share mutable state. Metadata entries are copied
// verbatim without trimming keys or values. p itself is never mutated.
func (p AgentParameters) Normalize() AgentParameters {
	return AgentParameters{
		Provider:         strings.TrimSpace(p.Provider),
		Model:            strings.TrimSpace(p.Model),
		ModelVersion:     strings.TrimSpace(p.ModelVersion),
		ReasoningMode:    strings.TrimSpace(p.ReasoningMode),
		ReasoningEffort:  strings.TrimSpace(p.ReasoningEffort),
		Temperature:      cloneFloat64(p.Temperature),
		TopP:             cloneFloat64(p.TopP),
		Harness:          strings.TrimSpace(p.Harness),
		HarnessVersion:   strings.TrimSpace(p.HarnessVersion),
		ClientVersion:    strings.TrimSpace(p.ClientVersion),
		PromptTemplateID: strings.TrimSpace(p.PromptTemplateID),
		SessionID:        strings.TrimSpace(p.SessionID),
		RunID:            strings.TrimSpace(p.RunID),
		ExecutionMode:    NormalizeExecutionMode(string(p.ExecutionMode)),
		Metadata:         cloneMetadata(p.Metadata),
	}
}

// Clone returns a deep copy of p. Unlike Normalize it preserves all values exactly.
func (p AgentParameters) Clone() AgentParameters {
	out := p
	out.Temperature = cloneFloat64(p.Temperature)
	out.TopP = cloneFloat64(p.TopP)
	out.Metadata = cloneMetadata(p.Metadata)
	return out
}

// IsAutonomous reports whether the declared execution mode is autonomous (ModeAuto or
// ModeTurbo). Unnormalized values and ModeUnknown are not autonomous. Call Normalize
// or Validate before relying on the result for canonical mode strings.
func (p AgentParameters) IsAutonomous() bool {
	return IsAutonomous(p.ExecutionMode)
}

// Validate checks p and returns an actionable error describing the first invalid
// field. It validates semantic values after trimming (as produced by Normalize) but
// rejects control characters in the raw input, including leading or trailing tabs,
// newlines, or other control runes. It never mutates p.
//
// Provider and Model are required and at most MaxFieldLength characters. Every other
// string field is optional and at most MaxFieldLength characters. ExecutionMode is
// normalized with NormalizeExecutionMode; unrecognized modes are accepted as
// ModeUnknown. Temperature, when set, must be finite and in [0, 2]; TopP, when set,
// must be finite and in (0, 1]. Metadata may have at most MaxMetadataEntries entries
// with nonblank keys of at most MaxMetadataKeyLength characters and values of at most
// MaxMetadataValueLength characters; control characters are rejected in keys and
// values too.
func (p AgentParameters) Validate() error {
	required := []struct {
		name  string
		value string
	}{
		{"provider", p.Provider},
		{"model", p.Model},
	}
	for _, field := range required {
		if err := validateRequired(field.name, field.value); err != nil {
			return err
		}
	}

	optional := []struct {
		name  string
		value string
	}{
		{"model_version", p.ModelVersion},
		{"reasoning_mode", p.ReasoningMode},
		{"reasoning_effort", p.ReasoningEffort},
		{"harness", p.Harness},
		{"harness_version", p.HarnessVersion},
		{"client_version", p.ClientVersion},
		{"prompt_template_id", p.PromptTemplateID},
		{"session_id", p.SessionID},
		{"run_id", p.RunID},
	}
	for _, field := range optional {
		if err := validateOptional(field.name, field.value); err != nil {
			return err
		}
	}

	if hasControl(string(p.ExecutionMode)) {
		return fmt.Errorf("agentmeta: execution_mode must not contain control characters")
	}

	if err := validateTemperature(p.Temperature); err != nil {
		return err
	}
	if err := validateTopP(p.TopP); err != nil {
		return err
	}
	if err := validateMetadata(p.Metadata); err != nil {
		return err
	}
	return nil
}

func validateRequired(name, raw string) error {
	if hasControl(raw) {
		return fmt.Errorf("agentmeta: %s must not contain control characters", name)
	}
	value := strings.TrimSpace(raw)
	if value == "" {
		return fmt.Errorf("agentmeta: %s is required and must not be blank", name)
	}
	if utf8.RuneCountInString(value) > MaxFieldLength {
		return fmt.Errorf("agentmeta: %s must be at most %d characters", name, MaxFieldLength)
	}
	return nil
}

func validateOptional(name, raw string) error {
	if hasControl(raw) {
		return fmt.Errorf("agentmeta: %s must not contain control characters", name)
	}
	if utf8.RuneCountInString(strings.TrimSpace(raw)) > MaxFieldLength {
		return fmt.Errorf("agentmeta: %s must be at most %d characters", name, MaxFieldLength)
	}
	return nil
}

func validateTemperature(v *float64) error {
	if v == nil {
		return nil
	}
	t := *v
	if math.IsNaN(t) || math.IsInf(t, 0) {
		return fmt.Errorf("agentmeta: temperature must be a finite number in [0, 2]")
	}
	if t < 0 || t > 2 {
		return fmt.Errorf("agentmeta: temperature must be in [0, 2], got %v", t)
	}
	return nil
}

func validateTopP(v *float64) error {
	if v == nil {
		return nil
	}
	t := *v
	if math.IsNaN(t) || math.IsInf(t, 0) {
		return fmt.Errorf("agentmeta: top_p must be a finite number in (0, 1]")
	}
	if t <= 0 || t > 1 {
		return fmt.Errorf("agentmeta: top_p must be in (0, 1], got %v", t)
	}
	return nil
}

func validateMetadata(metadata map[string]string) error {
	if len(metadata) > MaxMetadataEntries {
		return fmt.Errorf("agentmeta: metadata must have at most %d entries", MaxMetadataEntries)
	}
	if len(metadata) == 0 {
		return nil
	}
	keys := make([]string, 0, len(metadata))
	for key := range metadata {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if utf8.RuneCountInString(key) > MaxMetadataKeyLength {
			return fmt.Errorf("agentmeta: metadata key must be at most %d characters", MaxMetadataKeyLength)
		}
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("agentmeta: metadata key must not be blank")
		}
		if hasControl(key) {
			return fmt.Errorf("agentmeta: metadata key %q must not contain control characters", key)
		}
		value := metadata[key]
		if utf8.RuneCountInString(value) > MaxMetadataValueLength {
			return fmt.Errorf("agentmeta: metadata value for key %q must be at most %d characters", key, MaxMetadataValueLength)
		}
		if hasControl(value) {
			return fmt.Errorf("agentmeta: metadata value for key %q must not contain control characters", key)
		}
	}
	return nil
}

func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func cloneFloat64(v *float64) *float64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func cloneMetadata(metadata map[string]string) map[string]string {
	if metadata == nil {
		return nil
	}
	out := make(map[string]string, len(metadata))
	for key, value := range metadata {
		out[key] = value
	}
	return out
}
