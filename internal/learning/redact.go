package learning

import "github.com/ivangsm/corvo/internal/redact"

// redactString delegates to the shared redaction package. The wrapper preserves
// the package-local test/helper API used throughout learning.
func redactString(input string) (string, bool) {
	return redact.String(input)
}

// redactMetadataJSON delegates to the shared redaction package.
func redactMetadataJSON(input map[string]any) (string, bool, error) {
	return redact.MetadataJSON(input)
}
