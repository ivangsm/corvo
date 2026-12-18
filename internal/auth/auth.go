// Package auth provides API token cryptography and safe display helpers for Corvo.
//
// A plaintext token has the form TokenPrefix followed by unpadded URL-safe base64
// encoding of at least MinTokenBytes random bytes generated with crypto/rand. Callers
// must persist only the lowercase hex SHA-256 hash returned by HashToken or
// GenerateToken and must never log or store the plaintext token.
//
// Hints returned by GenerateToken are display-only prefixes (at most HintMaxLen
// characters). They reveal only the first few encoded characters and a trailing ASCII
// ellipsis, are not valid credentials, and must not be used for authentication or as
// a substitute for the token hash.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const (
	// TokenPrefix is the fixed prefix of every Corvo API token.
	TokenPrefix = "corvo_"
	// MinTokenBytes is the minimum number of random bytes a token must carry.
	MinTokenBytes = 32
	// TokenHashHexLength is the length of a SHA-256 hash encoded as lowercase hex.
	TokenHashHexLength = sha256.Size * 2

	// hintEncodedChars is the number of encoded characters shown in a hint.
	hintEncodedChars = 6
	hintSuffix       = "..."
	// HintMaxLen bounds the length of hints returned by GenerateToken.
	HintMaxLen = len(TokenPrefix) + hintEncodedChars + len(hintSuffix)
)

// GenerateToken creates a new random API token and its storage hash and display hint.
//
// It reads MinTokenBytes bytes from crypto/rand and encodes them with
// base64.RawURLEncoding. The returned plaintext is "corvo_" plus the encoding, hash is
// the lowercase hex SHA-256 of plain, and hint is a display-only string containing
// the token prefix, the first hintEncodedChars encoded characters, and "...". The
// hint is never a substring of plain and does not contain most of the secret; it
// cannot be verified or used as a credential.
func GenerateToken() (plain string, hash string, hint string, err error) {
	var raw [MinTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", "", fmt.Errorf("auth: generate token randomness: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw[:])
	plain = TokenPrefix + encoded
	hash = HashToken(plain)
	hint = TokenPrefix + encoded[:hintEncodedChars] + hintSuffix
	return plain, hash, hint, nil
}

// HashToken returns the lowercase hex SHA-256 digest of plain. It is deterministic
// for any input, including arbitrary or empty strings, and matches standard SHA-256.
func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// VerifyToken reports whether plain matches expectedHash.
//
// The comparison is constant-time over the decoded 32-byte digests using
// crypto/subtle.ConstantTimeCompare. expectedHash must be exactly 64 lowercase hex
// characters; uppercase hex, whitespace, wrong lengths, and any other malformed value
// are rejected. Empty plain or expectedHash values never verify.
func VerifyToken(plain, expectedHash string) bool {
	if plain == "" || len(expectedHash) != TokenHashHexLength {
		return false
	}
	if !isLowerHex(expectedHash) {
		return false
	}
	expected, err := hex.DecodeString(expectedHash)
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	sum := sha256.Sum256([]byte(plain))
	return subtle.ConstantTimeCompare(sum[:], expected) == 1
}

// ValidTokenShape reports whether plain has the canonical shape of a Corvo token:
// the TokenPrefix followed by canonical unpadded URL-safe base64 that decodes to at
// least MinTokenBytes bytes. Padding, whitespace, newlines, non-URL-safe base64
// characters, non-canonical trailing bits, wrong prefixes, and short payloads are
// rejected.
func ValidTokenShape(plain string) bool {
	if !strings.HasPrefix(plain, TokenPrefix) {
		return false
	}
	encoded := plain[len(TokenPrefix):]
	if encoded == "" || !isRawURLAlphabet(encoded) {
		return false
	}
	// Strict rejects non-zero trailing bits; the re-encode check guarantees canonical
	// encoding so no alternate spelling of the same bytes is accepted.
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(decoded) < MinTokenBytes {
		return false
	}
	return base64.RawURLEncoding.EncodeToString(decoded) == encoded
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isRawURLAlphabet(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
	}
	return true
}
