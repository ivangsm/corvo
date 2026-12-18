package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/events"
)

func TestAuditVerificationReasonOnlyForIntegrityErrors(t *testing.T) {
	if got := auditVerificationReason(errors.New("SELECT * FROM secret_internal_table failed")); got != "" {
		t.Fatalf("operational error produced exposed reason %q", got)
	}
	if got := auditVerificationReason(nil); got != "" {
		t.Fatalf("nil error produced reason %q", got)
	}
	integrity := &events.ChainIntegrityError{
		ChainID: "project:prj_1",
		EventID: "aud_1",
		Seq:     2,
		Reason:  "hash mismatch",
		Message: "events: audit chain \"project:prj_1\": event \"aud_1\" (seq 2) hash mismatch",
	}
	got := auditVerificationReason(integrity)
	if !strings.Contains(got, "audit chain") || !strings.Contains(got, "hash mismatch") {
		t.Fatalf("integrity reason = %q, want controlled integrity summary", got)
	}
}
