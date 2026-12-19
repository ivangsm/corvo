// Package redact provides deterministic secret redaction shared by Corvo
// services and outbound clients. Redaction replaces recognized credential forms
// and private blocks with [REDACTED] and is idempotent.
package redact

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

const placeholder = "[REDACTED]"

var (
	privateKeyBlockRE = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----.*?-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	privateKeyOpenRE  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----.*$`)
	privateBlockRE    = regexp.MustCompile(`(?is)<private>.*?</private>`)
	privateOpenRE     = regexp.MustCompile(`(?is)<private>.*$`)
	privateCloseRE    = regexp.MustCompile(`(?is)</private>`)
	uriCredsRE        = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^\s/@:]+):([^\s/@]+)@`)
	authBearerRE      = regexp.MustCompile(`(?i)(\bAuthorization[ \t]*:[ \t]*Bearer[ \t]+)([A-Za-z0-9._~+/=-]{3,})`)
	bearerRE          = regexp.MustCompile(`(?i)\bBearer[ \t]+([A-Za-z0-9._~+/=-]{4,})`)
	basicRE           = regexp.MustCompile(`(?i)\bBasic[ \t]+([A-Za-z0-9+/=.-]{4,})`)
	jwtRE             = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}(?:\.[A-Za-z0-9_-]{4,})?`)
	skKeyRE           = regexp.MustCompile(`\bsk-([A-Za-z0-9_-]{4,})`)
	ghKeyRE           = regexp.MustCompile(`(gh[pousr]_[A-Za-z0-9]{4,})`)
	slackKeyRE        = regexp.MustCompile(`(xox[baprs]-[A-Za-z0-9-]{4,})`)
	awsKeyRE          = regexp.MustCompile(`\b(AKIA[0-9A-Z]{16})\b`)
	// Corvo tokens are TokenPrefix plus unpadded URL-safe base64 of at least
	// 32 random bytes (43 characters). Requiring a long suffix avoids redacting
	// ordinary identifiers such as corvo_context or corvo_project.
	corvoTokenRE = regexp.MustCompile(`corvo_[A-Za-z0-9_-]{32,}`)
	// jsonSecretRE captures a quoted JSON key and its quoted string value. The
	// replacement callback applies the same sensitivity and placeholder rules
	// as key/value assignments so configuration flags like API_KEY_REQUIRED are
	// not treated as credentials.
	jsonSecretRE = regexp.MustCompile(`(?i)("([^"\\]*(?:password|passwd|pwd|api[_-]?key|apikey|access[_-]?key|accesskey|secret|token|credential|authorization|auth)[^"\\]*)"[ \t]*:[ \t]*)"((?:[^"\\]|\\.)*)"`)
	// kvSecretRE captures unquoted/quoted key=value or key: value assignments.
	// The replacement callback validates the key and value before redacting.
	kvSecretRE = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|passwd|pwd|api[_-]?key|apikey|access[_-]?key|accesskey|secret|token|credential)[A-Za-z0-9_.-]*)([ \t]*[:=][ \t]*)("[^"]*"|'[^']*'|[^\s,;]+)`)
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
	replace(uriCredsRE.ReplaceAllStringFunc(out, redactURICredentials))
	replace(authBearerRE.ReplaceAllStringFunc(out, redactAuthBearer))
	replace(bearerRE.ReplaceAllStringFunc(out, redactBearer))
	replace(basicRE.ReplaceAllStringFunc(out, redactBasic))
	replace(jwtRE.ReplaceAllString(out, placeholder))
	replace(skKeyRE.ReplaceAllStringFunc(out, redactSKKey))
	replace(ghKeyRE.ReplaceAllString(out, placeholder))
	replace(slackKeyRE.ReplaceAllString(out, placeholder))
	replace(awsKeyRE.ReplaceAllString(out, placeholder))
	replace(corvoTokenRE.ReplaceAllString(out, placeholder))
	replace(jsonSecretRE.ReplaceAllStringFunc(out, redactJSONAssignment))
	replace(kvSecretRE.ReplaceAllStringFunc(out, redactKeyValueAssignment))
	return out, out != input
}

func redactURICredentials(match string) string {
	m := uriCredsRE.FindStringSubmatch(match)
	if len(m) != 4 {
		return match
	}
	pass := strings.TrimSpace(m[3])
	if isPlaceholderValue(pass) {
		return match
	}
	return m[1] + placeholder + "@"
}

func looksLikeCredentialToken(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) < 6 || isPlaceholderValue(value) || strings.Contains(value, "...") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(value), "realm") {
		return false
	}
	hasDigit, hasUpper, hasSymbol := false, false, false
	for _, r := range value {
		switch {
		case unicode.IsDigit(r):
			hasDigit = true
		case unicode.IsUpper(r):
			hasUpper = true
		case strings.ContainsRune(".~+/=", r):
			hasSymbol = true
		}
	}
	if hasDigit || hasSymbol {
		return true
	}
	return hasUpper && len(value) >= 12
}

func redactAuthBearer(match string) string {
	m := authBearerRE.FindStringSubmatch(match)
	if len(m) != 3 || isPlaceholderValue(m[2]) {
		return match
	}
	return m[1] + placeholder
}

func redactBearer(match string) string {
	m := bearerRE.FindStringSubmatch(match)
	if len(m) != 2 || !looksLikeCredentialToken(m[1]) {
		return match
	}
	return "Bearer " + placeholder
}

func redactBasic(match string) string {
	m := basicRE.FindStringSubmatch(match)
	if len(m) != 2 || !looksLikeCredentialToken(m[1]) {
		return match
	}
	return "Basic " + placeholder
}

func redactSKKey(match string) string {
	m := skKeyRE.FindStringSubmatch(match)
	if len(m) != 2 || !looksLikeCredentialToken(m[1]) {
		return match
	}
	return placeholder
}

func redactJSONAssignment(match string) string {
	m := jsonSecretRE.FindStringSubmatch(match)
	if len(m) != 4 {
		return match
	}
	key := m[2]
	value := m[3]
	if !IsSensitiveKey(key) || isPlaceholderValue(value) {
		return match
	}
	return m[1] + `"` + placeholder + `"`
}

func redactKeyValueAssignment(match string) string {
	m := kvSecretRE.FindStringSubmatch(match)
	if len(m) != 4 {
		return match
	}
	key := m[1]
	sep := m[2]
	value := m[3]
	if strings.ContainsAny(key, "/\\") {
		return match
	}
	assignmentKey := key
	if strings.Contains(key, ".") {
		parts := strings.Split(key, ".")
		assignmentKey = parts[len(parts)-1]
	}
	compactKey := strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(assignmentKey))
	if compactKey == "credentials" {
		return match
	}
	if !IsSensitiveKey(assignmentKey) || isPlaceholderValue(value) {
		return match
	}
	// Preserve the original quoting style by replacing only the value token.
	return key + sep + placeholder
}

// placeholderValues are common non-secret values used in configuration examples,
// type flags, empty placeholders and template references. Redacting these
// destroys documentation without protecting a credential.
var placeholderValues = map[string]struct{}{
	"": {}, "null": {}, "none": {}, "nil": {}, "true": {}, "false": {},
	"yes": {}, "no": {}, "required": {}, "optional": {}, "auto": {}, "default": {},
	"example": {}, "changeme": {}, "change_me": {}, "replace_me": {}, "todo": {},
	"redacted": {}, "hidden": {}, "empty": {}, "unset": {}, "disabled": {}, "enabled": {},
	"test": {}, "test1234": {}, "postgres": {}, "pass": {}, "password": {},
	"dev_secret": {}, "demo": {}, "sample": {}, "user": {}, "usuario": {},
	"realm": {}, "realm=": {},
}

func isPlaceholderValue(raw string) bool {
	value := strings.TrimSpace(raw)
	if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
		value = strings.TrimSpace(value[1 : len(value)-1])
	}
	trimmed := strings.Trim(value, " \t\r\n`.,;:)]}\"'")
	if trimmed == "" || trimmed == placeholder {
		return true
	}
	value = trimmed
	if strings.HasPrefix(raw, "`") || strings.Contains(value, "`") {
		return true
	}
	if value == "" || value == placeholder {
		return true
	}
	lower := strings.ToLower(value)
	if _, ok := placeholderValues[lower]; ok {
		return true
	}
	// Template/env references, command substitutions and angle-bracket
	// placeholders are examples rather than literal credentials.
	for _, prefix := range []string{"$", "${", "$(", "{{", "<", "[", "(", "`", "%(", "your-", "your_", "your "} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	if strings.HasPrefix(lower, "your") && (strings.Contains(lower, "key") || strings.Contains(lower, "token") || strings.Contains(lower, "secret") || strings.Contains(lower, "password")) {
		return true
	}
	if strings.HasPrefix(lower, "my-") || strings.Contains(lower, "example") {
		return true
	}
	if strings.ContainsAny(value, "()") {
		return true
	}
	// Values that are only punctuation (e.g. a quote or closing parenthesis
	// captured after an empty assignment) are not secrets.
	hasAlnum := false
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlnum = true
			break
		}
	}
	return !hasAlnum
}

// IsSensitiveKey reports whether a metadata or assignment key looks
// credential-like, including prefixed or suffixed variants such as
// db_password, surreal_password, bootstrap_token, access_token,
// webhook_secret, or token. Non-secret counters, lengths, hints and
// configuration flags (e.g. tokenCount, token_length, API_KEY_REQUIRED,
// session_token_ttl) remain non-sensitive.
func IsSensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("-", "", "_", "", " ", "", ".", "").Replace(normalized)
	if normalized == "" {
		return false
	}
	for _, suffix := range []string{
		"count", "length", "total", "hint", "required", "enabled", "disabled",
		"name", "path", "url", "uri", "file", "dir", "directory", "header",
		"prefix", "suffix", "mode", "type", "format", "version", "ttl",
		"interval", "size", "limit", "max", "min", "expires", "expiry",
		"algorithm", "issuer", "status", "source", "provider", "id", "ids",
	} {
		if strings.HasSuffix(normalized, suffix) {
			return false
		}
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
