package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func encodePayload(n int, fill byte) string {
	raw := make([]byte, n)
	for i := range raw {
		raw[i] = fill
	}
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func flipLast(s string) string {
	last := s[len(s)-1]
	replacement := byte('A')
	if last == 'A' {
		replacement = 'B'
	}
	return s[:len(s)-1] + string(replacement)
}

func TestGenerateTokenShape(t *testing.T) {
	for i := 0; i < 200; i++ {
		plain, hash, hint, err := GenerateToken()
		if err != nil {
			t.Fatalf("GenerateToken: %v", err)
		}
		if !strings.HasPrefix(plain, TokenPrefix) {
			t.Fatalf("token %q missing prefix", plain)
		}
		if !ValidTokenShape(plain) {
			t.Fatalf("generated token %q failed shape validation", plain)
		}

		encoded := strings.TrimPrefix(plain, TokenPrefix)
		// 32 bytes encode to ceil(32*8/6) = 43 unpadded base64url characters.
		if len(encoded) != 43 {
			t.Fatalf("encoded length = %d, want 43", len(encoded))
		}
		if strings.ContainsAny(plain, "=+/") {
			t.Fatalf("token %q is not unpadded URL-safe base64", plain)
		}
		for j := 0; j < len(encoded); j++ {
			c := encoded[j]
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				t.Fatalf("token %q contains non-url-safe character %q", plain, c)
			}
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil {
			t.Fatalf("decode generated token: %v", err)
		}
		if len(raw) != MinTokenBytes {
			t.Fatalf("entropy bytes = %d, want %d", len(raw), MinTokenBytes)
		}

		if TokenHashHexLength != 64 || len(hash) != TokenHashHexLength {
			t.Fatalf("hash length = %d, TokenHashHexLength = %d, want 64", len(hash), TokenHashHexLength)
		}
		if !isLowerHex(hash) {
			t.Fatalf("hash %q is not lowercase hex", hash)
		}
		if hash != HashToken(plain) {
			t.Fatalf("hash does not equal HashToken(plain)")
		}
		if !VerifyToken(plain, hash) {
			t.Fatalf("VerifyToken rejected generated token")
		}

		if len(hint) == 0 || len(hint) > 16 || len(hint) > HintMaxLen {
			t.Fatalf("hint length = %d, want 1..16", len(hint))
		}
		wantHint := TokenPrefix + encoded[:6] + "..."
		if hint != wantHint {
			t.Fatalf("hint = %q, want %q", hint, wantHint)
		}
		if hint == plain {
			t.Fatalf("hint equals plaintext token")
		}
		if strings.Contains(plain, hint) || strings.Contains(hint, plain) {
			t.Fatalf("hint %q and plaintext token overlap fully: %q", hint, plain)
		}
		if strings.Contains(hint, hash) || strings.Contains(hash, hint) {
			t.Fatalf("hint %q overlaps token hash", hint)
		}
		if VerifyToken(hint, hash) {
			t.Fatalf("hint verified as a credential")
		}
	}
}

func TestGenerateTokenUniqueness(t *testing.T) {
	const calls = 2000
	plains := make(map[string]struct{}, calls)
	hashes := make(map[string]struct{}, calls)
	for i := 0; i < calls; i++ {
		plain, hash, _, err := GenerateToken()
		if err != nil {
			t.Fatalf("GenerateToken: %v", err)
		}
		if _, dup := plains[plain]; dup {
			t.Fatalf("duplicate plaintext token generated: %q", plain)
		}
		if _, dup := hashes[hash]; dup {
			t.Fatalf("duplicate token hash generated: %q", hash)
		}
		plains[plain] = struct{}{}
		hashes[hash] = struct{}{}
	}
}

func TestHashToken(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"hello", "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"},
	}

	for _, tc := range cases {
		got := HashToken(tc.in)
		if got != tc.want {
			t.Fatalf("HashToken(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	sum := sha256.Sum256([]byte("arbitrary input \x00 con ñandú"))
	want := hex.EncodeToString(sum[:])
	if got := HashToken("arbitrary input \x00 con ñandú"); got != want {
		t.Fatalf("HashToken arbitrary = %q, want %q", got, want)
	}
	if strings.ToLower(HashToken("X")) != HashToken("X") {
		t.Fatalf("HashToken must be lowercase")
	}
	if HashToken("x") == HashToken("X") {
		t.Fatalf("HashToken must be case-sensitive")
	}
	if HashToken("x") != HashToken("x") {
		t.Fatalf("HashToken must be deterministic")
	}
	if len(HashToken("anything")) != 64 {
		t.Fatalf("hash length = %d, want 64", len(HashToken("anything")))
	}
}

func TestVerifyToken(t *testing.T) {
	plain, hash, hint, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if !VerifyToken(plain, hash) {
		t.Fatalf("valid token did not verify")
	}

	otherPlain, otherHash, _, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if VerifyToken(otherPlain, hash) {
		t.Fatalf("different token verified against hash")
	}
	if VerifyToken(plain, otherHash) {
		t.Fatalf("token verified against different hash")
	}

	tamperedPlain := flipLast(plain)
	if tamperedPlain == plain {
		t.Fatalf("test failed to tamper plaintext")
	}
	if VerifyToken(tamperedPlain, hash) {
		t.Fatalf("tampered token verified")
	}

	tamperedHash := flipLast(hash)
	if tamperedHash == hash {
		t.Fatalf("test failed to tamper hash")
	}
	if VerifyToken(plain, tamperedHash) {
		t.Fatalf("tampered hash verified")
	}

	if VerifyToken(hint, hash) {
		t.Fatalf("display hint verified as token")
	}
	if VerifyToken("", hash) {
		t.Fatalf("empty plaintext verified")
	}
	if VerifyToken(plain, "") {
		t.Fatalf("empty hash verified")
	}
	if VerifyToken("", "") {
		t.Fatalf("empty inputs verified")
	}
	if VerifyToken("", HashToken("")) {
		t.Fatalf("empty plaintext verified against SHA-256 of empty string")
	}

	upperHash := strings.ToUpper(HashToken("known-plaintext"))
	if upperHash == HashToken("known-plaintext") {
		t.Fatalf("test hash unexpectedly has no letters")
	}
	if VerifyToken("known-plaintext", upperHash) {
		t.Fatalf("uppercase hash accepted")
	}
	if !VerifyToken("known-plaintext", HashToken("known-plaintext")) {
		t.Fatalf("nonempty arbitrary plaintext with matching lowercase hash rejected")
	}

	malformed := []string{
		hash[:63],
		hash + "0",
		hash[:32] + "g" + hash[33:],
		hash[:32] + "G" + hash[33:],
		" " + hash[:63],
		hash[:63] + " ",
		hash[:16] + "-" + hash[17:],
		strings.Repeat("0", 64),
		strings.Repeat("A", 64),
	}
	for _, bad := range malformed {
		if VerifyToken(plain, bad) {
			t.Fatalf("malformed hash %q verified", bad)
		}
	}
}

func TestValidTokenShape(t *testing.T) {
	// 32 bytes all zero encode to 43 'A' characters under RawURLEncoding.
	valid32 := encodePayload(32, 0)
	if len(valid32) != len(TokenPrefix)+43 {
		t.Fatalf("unexpected 32-byte fixture length %d", len(valid32))
	}
	validCases := []string{
		valid32,
		encodePayload(32, 0xff),
		encodePayload(33, 0x5a),
		encodePayload(64, 0x00),
	}
	for i := 0; i < 50; i++ {
		plain, _, _, err := GenerateToken()
		if err != nil {
			t.Fatalf("GenerateToken: %v", err)
		}
		validCases = append(validCases, plain)
	}
	for _, tc := range validCases {
		if !ValidTokenShape(tc) {
			t.Fatalf("ValidTokenShape rejected valid token %q", tc)
		}
	}

	encoded32 := strings.TrimPrefix(valid32, TokenPrefix)
	nonCanonical := valid32[:len(valid32)-1] + "B"
	if nonCanonical == valid32 {
		t.Fatalf("failed to build non-canonical fixture")
	}
	invalidCases := map[string]string{
		"empty":              "",
		"prefix only":        TokenPrefix,
		"wrong case prefix":  "Corvo_" + encoded32,
		"wrong prefix":       "tok_" + encoded32,
		"missing underscore": "corvo" + encoded32,
		"31 bytes":           encodePayload(31, 0),
		"31 bytes nonzero":   encodePayload(31, 0xa5),
		"0 bytes":            encodePayload(0, 0),
		"padded":             valid32 + "=",
		"double padded":      valid32 + "==",
		"truncated":          valid32[:len(valid32)-1],
		"truncated by 4":     valid32[:len(valid32)-4],
		"non-canonical bits": nonCanonical,
		"std base64 plus":    valid32[:len(valid32)-1] + "+",
		"std base64 slash":   valid32[:len(valid32)-1] + "/",
		"invalid char":       valid32[:len(valid32)-1] + "!",
		"trailing space":     valid32 + " ",
		"leading space":      " " + valid32,
		"trailing newline":   valid32 + "\n",
		"internal newline":   valid32[:10] + "\n" + valid32[10:],
		"internal tab":       valid32[:10] + "\t" + valid32[10:],
		"trailing CR":        valid32 + "\r",
		"non-ascii":          valid32[:len(valid32)-1] + "é",
	}
	for name, tc := range invalidCases {
		if ValidTokenShape(tc) {
			t.Fatalf("ValidTokenShape accepted invalid case %q (%q)", name, tc)
		}
	}
}
