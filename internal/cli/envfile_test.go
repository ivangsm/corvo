package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOpenCodeEnvParsesCRLFWhitespaceAndEqualsValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.env")
	raw := "  CORVO_URL = http://example.test:8080/path?x=y  \r\n" +
		"# comment\r\n" +
		"CORVO_TOKEN = tok=with=equals \r\n" +
		"CORVO_PROJECT_ID= prj_env \r\n" +
		"export CORVO_URL=ignored\r\n" +
		"UNKNOWN_KEY=ignored\r\n" +
		"not-a-pair\r\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got := loadOpenCodeEnv(func(key string) string {
		if key == "CORVO_OPENCODE_ENV" {
			return "  " + path + "  "
		}
		return ""
	})
	if got["CORVO_URL"] != "http://example.test:8080/path?x=y" {
		t.Fatalf("CORVO_URL = %q", got["CORVO_URL"])
	}
	if got["CORVO_TOKEN"] != "tok=with=equals" {
		t.Fatalf("CORVO_TOKEN = %q", got["CORVO_TOKEN"])
	}
	if got["CORVO_PROJECT_ID"] != "prj_env" {
		t.Fatalf("CORVO_PROJECT_ID = %q", got["CORVO_PROJECT_ID"])
	}
	if _, ok := got["UNKNOWN_KEY"]; ok {
		t.Fatalf("UNKNOWN_KEY should be ignored")
	}
	if _, ok := got["export CORVO_URL"]; ok {
		t.Fatalf("export-prefixed key should not be parsed")
	}
}
