package identity

import (
	"strings"
	"testing"
)

func TestDecodeTokenScopesFailClosed(t *testing.T) {
	t.Run("legacy rows without scopes_json are unscoped", func(t *testing.T) {
		for _, row := range []map[string]any{
			{"id": "tok_1"},
			{"id": "tok_1", "scopes_json": nil},
			{"id": "tok_1", "scopes_json": "NONE"},
			{"id": "tok_1", "scopes_json": "[]"},
		} {
			token, err := decodeToken(row)
			if err != nil {
				t.Fatalf("decodeToken(%#v) error = %v", row, err)
			}
			if token.Scopes == nil || len(token.Scopes) != 0 {
				t.Fatalf("decodeToken(%#v) scopes = %#v, want non-nil empty", row, token.Scopes)
			}
		}
	})

	t.Run("valid scopes are decoded", func(t *testing.T) {
		token, err := decodeToken(map[string]any{
			"id":          "tok_1",
			"scopes_json": `[{"type":"project","id":"prj_1","access":"read"}]`,
		})
		if err != nil {
			t.Fatalf("decodeToken valid scopes: %v", err)
		}
		if len(token.Scopes) != 1 || token.Scopes[0].Type != "project" || token.Scopes[0].ID != "prj_1" || token.Scopes[0].Access != "read" {
			t.Fatalf("scopes = %#v", token.Scopes)
		}
	})

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "null", raw: "null", want: "null"},
		{name: "whitespace null", raw: "  null  ", want: "null"},
		{name: "malformed JSON", raw: `{"type":`, want: "decode token scopes"},
		{name: "object instead of array", raw: `{"type":"project","id":"prj_1","access":"read"}`, want: "decode token scopes"},
		{name: "unknown type", raw: `[{"type":"organization","id":"org_1","access":"read"}]`, want: "scope type"},
		{name: "unknown access", raw: `[{"type":"project","id":"prj_1","access":"admin"}]`, want: "scope access"},
		{name: "blank id", raw: `[{"type":"project","id":"  ","access":"read"}]`, want: "scope id"},
		{name: "null scope element", raw: `[null]`, want: "scope type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeToken(map[string]any{"id": "tok_1", "scopes_json": tc.raw})
			if err == nil {
				t.Fatalf("decodeToken accepted %q", tc.raw)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("decodeToken error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}
