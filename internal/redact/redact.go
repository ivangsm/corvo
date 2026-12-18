// Package redact provides deterministic secret redaction shared by Corvo
// services and outbound clients. Redaction replaces recognized credential forms
// and private blocks with [REDACTED] and is idempotent.
package redact

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

const placeholder = "[REDACTED]"

var (
	privateKeyBlockRE = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----.*?-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	privateKeyOpenRE  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----.*$`)
	privateBlockRE    = regexp.MustCompile(`(?is)<private>.*?</private>`)
	privateOpenRE     = regexp.MustCompile(`(?is)<private>.*$`)
	privateCloseRE    = regexp.MustCompile(`(?is)</private>`)
	uriCredsRE        = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^\s/@:]+):([^\s/@]+)@`)
	bearerRE          = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{3,}`)
	basicRE           = regexp.MustCompile(`(?i)\bBasic\s+[A-Za-z0-9+/=.-]{3,}`)
	jwtRE             = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}(?:\.[A-Za-z0-9_-]{4,})?`)
	skKeyRE           = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{4,}`)
	ghKeyRE           = regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{4,}`)
	slackKeyRE        = regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{4,}`)
	awsKeyRE          = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	corvoTokenRE      = regexp.MustCompile(`corvo_[A-Za-z0-9_-]{4,}`)
	jsonSecretRE      = regexp.MustCompile(`(?i)("(?:[^"\\]*(?:password|passwd|pwd|api[_-]?key|apikey|access[_-]?key|accesskey|secret|token|credential|authorization|auth)[^"\\]*)"\s*:\s*)"(?:[^"\\]|\\.)*"`)
	kvSecretRE        = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|passwd|pwd|api[_-]?key|apikey|access[_-]?key|accesskey|secret|token|credential)[A-Za-z0-9_.-]*)(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
)

// String applies deterministic redaction to user-supplied text. It removes
// private-tag blocks, private key blocks, URI credentials, Authorization
// Bearer/Basic credentials, JWTs, common API token forms, JSON and key/value
// secret assignments (including prefixed/suffixed key names), replacing each
// with [REDACTED]. It reports whether the value changed.
func String(input string) (string, bool) {
	out := input
	replace := func(value string) {
		if value != out {
			out = value
		}
	}
	replace(privateKeyBlockRE.ReplaceAllString(out, placeholder))
	replace(privateKeyOpenRE.ReplaceAllString(out, placeholder))
	replace(privateBlockRE.ReplaceAllString(out, placeholder))
	replace(privateOpenRE.ReplaceAllString(out, placeholder))
	replace(privateCloseRE.ReplaceAllString(out, placeholder))
	replace(uriCredsRE.ReplaceAllString(out, `${1}[REDACTED]@`))
	replace(bearerRE.ReplaceAllString(out, "Bearer "+placeholder))
	replace(basicRE.ReplaceAllString(out, "Basic "+placeholder))
	replace(jwtRE.ReplaceAllString(out, placeholder))
	replace(skKeyRE.ReplaceAllString(out, placeholder))
	replace(ghKeyRE.ReplaceAllString(out, placeholder))
	replace(slackKeyRE.ReplaceAllString(out, placeholder))
	replace(awsKeyRE.ReplaceAllString(out, placeholder))
	replace(corvoTokenRE.ReplaceAllString(out, placeholder))
	replace(jsonSecretRE.ReplaceAllString(out, `${1}"`+placeholder+`"`))
	replace(kvSecretRE.ReplaceAllString(out, `${1}${2}`+placeholder))
	return out, out != input
}

// IsSensitiveKey reports whether a metadata key looks credential-like, including
// prefixed or suffixed variants such as db_password, surreal_password,
// bootstrap_token, access_token, webhook_secret, or token. Non-secret counters
// and lengths (e.g. tokenCount, token_length) remain non-sensitive.
func IsSensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("-", "", "_", "", " ", "", ".", "").Replace(normalized)
	if normalized == "" {
		return false
	}
	if strings.HasSuffix(normalized, "count") || strings.HasSuffix(normalized, "length") ||
		strings.HasSuffix(normalized, "total") || strings.HasSuffix(normalized, "hint") {
		return false
	}
	bases := []string{
		"password", "passwd", "pwd", "secret", "token",
		"apikey", "accesskey", "secretkey", "privatekey",
		"authorization", "auth", "credential", "credentials",
		"clientsecret", "bearertoken", "refreshtoken", "sessiontoken",
		"accesstoken", "authtoken",
	}
	for _, base := range bases {
		if normalized == base {
			return true
		}
	}
	for _, base := range bases {
		if strings.HasSuffix(normalized, base) {
			return true
		}
	}
	// Prefixed variants such as password_reset or secret_value. Do not treat a
	// bare "auth" prefix as sensitive to avoid redacting words like author.
	for _, base := range []string{"password", "passwd", "pwd", "apikey", "accesskey", "secretkey", "clientsecret"} {
		if strings.HasPrefix(normalized, base) {
			return true
		}
	}
	return false
}

// MetadataJSON validates that metadata is JSON-serializable, recursively
// redacts string values and values under credential-like keys, and returns a
// deterministic compact JSON encoding with sorted object keys. An empty map
// returns an empty string so callers can store NONE.
func MetadataJSON(input map[string]any) (string, bool, error) {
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
			if IsSensitiveKey(key) {
				if entry == nil {
					out[key] = nil
					continue
				}
				if text, ok := entry.(string); ok && text == placeholder {
					out[key] = text
					continue
				}
				out[key] = placeholder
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
		redacted, changed := String(typed)
		return redacted, changed
	default:
		return value, false
	}
}
