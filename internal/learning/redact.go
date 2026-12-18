package learning

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

const redactedPlaceholder = "[REDACTED]"

var (
	privateKeyBlockRE = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----.*?-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	privateKeyOpenRE  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----.*$`)
	privateBlockRE    = regexp.MustCompile(`(?is)<private>.*?</private>`)
	privateOpenRE     = regexp.MustCompile(`(?is)<private>.*$`)
	privateCloseRE    = regexp.MustCompile(`(?is)</private>`)
	bearerRE          = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{3,}`)
	skKeyRE           = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{4,}`)
	awsKeyRE          = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	corvoTokenRE      = regexp.MustCompile(`\bcorvo_[A-Za-z0-9_-]{4,}\b`)
	jsonSecretRE      = regexp.MustCompile(`(?i)("(?:password|passwd|pwd|api[_-]?key|apikey|access[_-]?key|secret|token)"\s*:\s*)"(?:[^"\\]|\\.)*"`)
	kvSecretRE        = regexp.MustCompile(`(?i)\b(password|passwd|pwd|api[_-]?key|apikey|access[_-]?key|secret|token)(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
)

// redactString applies deterministic redaction to user-supplied text. It
// removes private-tag blocks, private key blocks, common credential forms, and
// Corvo API token strings, replacing each with [REDACTED]. It reports whether
// the value changed.
func redactString(input string) (string, bool) {
	out := input
	replace := func(value string) {
		if value != out {
			out = value
		}
	}
	replace(privateKeyBlockRE.ReplaceAllString(out, redactedPlaceholder))
	replace(privateKeyOpenRE.ReplaceAllString(out, redactedPlaceholder))
	replace(privateBlockRE.ReplaceAllString(out, redactedPlaceholder))
	replace(privateOpenRE.ReplaceAllString(out, redactedPlaceholder))
	replace(privateCloseRE.ReplaceAllString(out, redactedPlaceholder))
	replace(bearerRE.ReplaceAllString(out, "Bearer "+redactedPlaceholder))
	replace(skKeyRE.ReplaceAllString(out, redactedPlaceholder))
	replace(awsKeyRE.ReplaceAllString(out, redactedPlaceholder))
	replace(corvoTokenRE.ReplaceAllString(out, redactedPlaceholder))
	replace(jsonSecretRE.ReplaceAllString(out, `${1}"`+redactedPlaceholder+`"`))
	replace(kvSecretRE.ReplaceAllString(out, `${1}${2}`+redactedPlaceholder))
	return out, out != input
}

func isSensitiveMetadataKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("-", "", "_", "", " ", "").Replace(normalized)
	switch normalized {
	case "password", "passwd", "pwd", "secret", "token",
		"apikey", "accesskey", "secretkey", "privatekey",
		"authorization", "auth", "credential", "credentials",
		"clientsecret", "bearertoken", "refreshtoken", "sessiontoken",
		"accesstoken", "authtoken":
		return true
	default:
		return false
	}
}

// redactMetadataJSON validates that metadata is JSON-serializable, recursively
// redacts string values and values under credential-like keys, and returns a
// deterministic compact JSON encoding with sorted object keys. An empty map
// returns an empty string so callers can store NONE.
func redactMetadataJSON(input map[string]any) (string, bool, error) {
	if len(input) == 0 {
		return "", false, nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return "", false, err
	}
	var normalized any
	if err := json.Unmarshal(raw, &normalized); err != nil {
		return "", false, err
	}
	redactedValue, changed := redactJSONValue(normalized)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(redactedValue); err != nil {
		return "", false, err
	}
	return strings.TrimSuffix(buf.String(), "\n"), changed, nil
}

func redactJSONValue(value any) (any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		changed := false
		for key, entry := range typed {
			if isSensitiveMetadataKey(key) {
				if entry == nil {
					out[key] = nil
					continue
				}
				if text, ok := entry.(string); ok && text == redactedPlaceholder {
					out[key] = text
					continue
				}
				out[key] = redactedPlaceholder
				changed = true
				continue
			}
			redacted, entryChanged := redactJSONValue(entry)
			out[key] = redacted
			if entryChanged {
				changed = true
			}
		}
		return out, changed
	case []any:
		out := make([]any, len(typed))
		changed := false
		for i, entry := range typed {
			redacted, entryChanged := redactJSONValue(entry)
			out[i] = redacted
			if entryChanged {
				changed = true
			}
		}
		return out, changed
	case string:
		redacted, changed := redactString(typed)
		return redacted, changed
	default:
		return value, false
	}
}
