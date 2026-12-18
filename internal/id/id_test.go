package id

import (
	"errors"
	"strings"
	"testing"
)

func TestNewAndValid(t *testing.T) {
	got, err := New("org")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !Valid("org", got) {
		t.Fatalf("generated id %q did not validate", got)
	}
	if !strings.HasPrefix(got, "org_") || len(got) != len("org_")+32 {
		t.Fatalf("unexpected shape %q", got)
	}
	if Valid("prj", got) {
		t.Fatalf("id validated for wrong prefix")
	}
	other, err := New("org")
	if err != nil {
		t.Fatalf("New second: %v", err)
	}
	if got == other {
		t.Fatalf("generated duplicate id")
	}
}

func TestNewRejectsInvalidPrefix(t *testing.T) {
	for _, prefix := range []string{"", "ORG!", "with-dash", "thisprefixistoolong"} {
		if _, err := New(prefix); !errors.Is(err, ErrInvalidPrefix) {
			t.Fatalf("New(%q) error = %v, want ErrInvalidPrefix", prefix, err)
		}
	}
}

func TestValidRejectsMalformed(t *testing.T) {
	cases := []string{
		"",
		"org_",
		"org_123",
		"org_" + strings.Repeat("g", 32),
		"org_" + strings.Repeat("A", 32),
		"org_" + strings.Repeat("a", 31),
		"org_" + strings.Repeat("a", 33),
		"org_" + strings.Repeat("a", 32) + " ",
	}
	for _, c := range cases {
		if Valid("org", c) {
			t.Fatalf("Valid accepted malformed id %q", c)
		}
	}
}
