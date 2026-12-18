package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
	"github.com/ivangsm/corvo/internal/httpapi"
	"github.com/ivangsm/corvo/internal/identity"
)

const (
	// sessionCookieName holds the plaintext API token for SPA sessions. The
	// cookie is HttpOnly, SameSite=Strict, and scoped to Path=/.
	sessionCookieName = "corvo_session"
	// csrfCookieName is the double-submit CSRF cookie. It is intentionally
	// readable by same-origin scripts (HttpOnly=false) and must match the
	// X-CSRF-Token header on mutating cookie-authenticated requests.
	csrfCookieName = "corvo_csrf"
	// csrfHeaderName carries the CSRF token on mutating SPA requests.
	csrfHeaderName = "X-CSRF-Token"

	defaultSessionCookieTTL = 7 * 24 * time.Hour
)

type createSessionRequest struct {
	Token string `json:"token"`
}

type sessionResponse struct {
	CSRFToken    string                   `json:"csrf_token"`
	Principal    identity.Principal       `json:"principal"`
	AgentProfile *identity.AgentProfile   `json:"agent_profile,omitempty"`
	Token        identity.TokenMetadata   `json:"token"`
}

// requestSessionToken selects the credential for an API request. A valid
// Authorization: Bearer header always wins (API/CLI/MCP behavior is unchanged).
// Any non-empty Authorization header that is not a valid Bearer header is
// rejected rather than falling back to cookies. Only when no Authorization
// header is present does the SPA session cookie participate.
func requestSessionToken(r *http.Request) (token string, viaCookie bool, ok bool) {
	if bearer, bearerOK := bearerToken(r.Header); bearerOK {
		return bearer, false, true
	}
	if len(r.Header.Values("Authorization")) > 0 {
		return "", false, false
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return "", false, false
	}
	return cookie.Value, true, true
}

func isSafeSessionMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// validCSRFRequest enforces double-submit CSRF: the X-CSRF-Token header must
// equal the non-HttpOnly corvo_csrf cookie in constant time.
func validCSRFRequest(r *http.Request) bool {
	values := r.Header.Values(csrfHeaderName)
	if len(values) != 1 {
		return false
	}
	provided := values[0]
	cookie, err := r.Cookie(csrfCookieName)
	if err != nil || cookie.Value == "" || provided == "" {
		return false
	}
	return constantTimeEqualStrings(provided, cookie.Value)
}

func constantTimeEqualStrings(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

// sameOriginRequest is a defense-in-depth check for cookie-authenticated
// mutations. Browsers send Sec-Fetch-Site and/or Origin automatically; curl,
// CLI clients, and tests without those headers remain unaffected.
func sameOriginRequest(r *http.Request) bool {
	if site := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); site != "" {
		if !strings.EqualFold(site, "same-origin") {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" {
			return false
		}
		if !strings.EqualFold(parsed.Host, r.Host) {
			return false
		}
		if r.TLS != nil && !strings.EqualFold(parsed.Scheme, "https") {
			return false
		}
	}
	return true
}

func secureCookieRequest(r *http.Request) bool {
	return r != nil && r.TLS != nil
}

func validCSRFTokenValue(value string) bool {
	if len(value) < 32 || len(value) > 128 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func generateCSRFToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func sessionCookieMaxAge(auth identity.Authenticated, now time.Time) int {
	maxAge := defaultSessionCookieTTL
	if auth.Token.ExpiresAt != nil && strings.TrimSpace(*auth.Token.ExpiresAt) != "" {
		raw := strings.TrimSpace(*auth.Token.ExpiresAt)
		var expires time.Time
		var err error
		if parsed, parseErr := time.Parse(time.RFC3339Nano, raw); parseErr == nil {
			expires = parsed
			err = nil
		} else {
			expires, err = time.Parse(time.RFC3339, raw)
		}
		if err == nil {
			if remaining := expires.Sub(now); remaining < maxAge {
				maxAge = remaining
			}
		}
	}
	if maxAge <= 0 {
		return 1
	}
	seconds := int(maxAge / time.Second)
	if seconds < 1 {
		return 1
	}
	return seconds
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secureCookieRequest(r),
		MaxAge:   maxAge,
		Expires:  time.Now().Add(time.Duration(maxAge) * time.Second),
	})
}

func setCSRFCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Secure:   secureCookieRequest(r),
		MaxAge:   maxAge,
		Expires:  time.Now().Add(time.Duration(maxAge) * time.Second),
	})
}

func clearSessionCookies(w http.ResponseWriter, r *http.Request) {
	secure := secureCookieRequest(r)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	})
}

// handleCreateSession is the public SPA login endpoint. It validates the
// presented API token and exchanges it for an HttpOnly session cookie plus a
// double-submit CSRF cookie. The plaintext token is never returned in JSON.
func (s *server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if err := decodeJSONBody(w, r, &req); err != nil {
		httpapi.WriteError(w, r, err)
		return
	}
	if s.identity == nil {
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	auth, err := s.identity.AuthenticateToken(r.Context(), req.Token)
	if err != nil {
		httpapi.WriteError(w, r, apperr.Unauthenticated("invalid or expired token"))
		return
	}
	csrf, err := generateCSRFToken()
	if err != nil {
		httpapi.WriteError(w, r, apperr.Internal("failed to create session"))
		return
	}
	maxAge := sessionCookieMaxAge(auth, time.Now())
	setSessionCookie(w, r, req.Token, maxAge)
	setCSRFCookie(w, r, csrf, maxAge)
	httpapi.WriteJSON(w, http.StatusOK, sessionResponse{
		CSRFToken:    csrf,
		Principal:    auth.Principal,
		AgentProfile: auth.AgentProfile,
		Token:        auth.Token,
	})
}

// handleGetSession restores the current SPA session from the HttpOnly cookie
// (or Bearer token). It returns the CSRF token needed for subsequent
// mutations and refreshes the CSRF cookie when it is missing or malformed.
func (s *server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	csrf := ""
	if cookie, err := r.Cookie(csrfCookieName); err == nil && validCSRFTokenValue(cookie.Value) {
		csrf = cookie.Value
	}
	if csrf == "" {
		generated, err := generateCSRFToken()
		if err != nil {
			httpapi.WriteError(w, r, apperr.Internal("failed to restore session"))
			return
		}
		csrf = generated
		setCSRFCookie(w, r, csrf, sessionCookieMaxAge(ac.auth, time.Now()))
	}
	httpapi.WriteJSON(w, http.StatusOK, sessionResponse{
		CSRFToken:    csrf,
		Principal:    ac.auth.Principal,
		AgentProfile: ac.auth.AgentProfile,
		Token:        ac.auth.Token,
	})
}

// handleDeleteSession revokes the current session token on the server and
// always clears both session cookies. Cookie-authenticated DELETE requests are
// protected by the CSRF check in the authenticated middleware. If server-side
// revocation fails, cookies are still cleared and the failure is surfaced as a
// controlled error response rather than hidden.
func (s *server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	ac, ok := requireAuthContext(w, r)
	if !ok {
		return
	}
	if s.identity == nil {
		clearSessionCookies(w, r)
		httpapi.WriteError(w, r, apperr.Unavailable("identity service unavailable"))
		return
	}
	revokeErr := s.identity.RevokeToken(r.Context(), ac.actor, ac.meta, ac.actor.OrgID, ac.auth.Token.ID)
	clearSessionCookies(w, r)
	if revokeErr != nil {
		httpapi.WriteError(w, r, revokeErr)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
