// Package id creates and validates opaque, prefixed identifiers exposed by Corvo's APIs.
package id

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

const (
	PrefixRequest      = "req"
	PrefixOrganization = "org"
	PrefixWorkspace    = "wsp"
	PrefixProject      = "prj"
	PrefixPrincipal    = "prn"
	PrefixAgentProfile = "agt"
	PrefixAPIToken     = "tok"
	PrefixAuditEvent   = "aud"
	PrefixOutboxEvent  = "evt"
	PrefixMemory       = "mem"
	PrefixRevision     = "rev"
	PrefixAnchor       = "anc"
	PrefixEdge         = "edg"
	PrefixWorkflow     = "wfl"
	PrefixTask         = "tsk"
	PrefixHandoff      = "hof"
	PrefixTimeEntry    = "tim"
	PrefixInstruction  = "ins"
	PrefixCaptureEvent = "cap"
	PrefixLesson       = "les"
	PrefixMistake      = "mst"
	PrefixConflict     = "cnf"
	PrefixConfirmation = "cfm"
	PrefixFeedback     = "fbk"
	PrefixTransaction  = "txn"
)

// New returns a random opaque identifier with the form "<prefix>_<32 hex chars>".
func New(prefix string) (string, error) {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if !validPrefix(prefix) {
		return "", ErrInvalidPrefix
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

// Valid reports whether value is a well-formed identifier for prefix.
func Valid(prefix, value string) bool {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if !validPrefix(prefix) || !strings.HasPrefix(value, prefix+"_") {
		return false
	}
	rest := strings.TrimPrefix(value, prefix+"_")
	if len(rest) != 32 || rest != strings.ToLower(rest) {
		return false
	}
	_, err := hex.DecodeString(rest)
	return err == nil
}

func validPrefix(prefix string) bool {
	if prefix == "" || len(prefix) > 12 {
		return false
	}
	for _, r := range prefix {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}
