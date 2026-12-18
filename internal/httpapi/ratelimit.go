package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ivangsm/corvo/internal/apperr"
)

const (
	defaultRateLimitRPS          = 500.0
	defaultRateLimitBurst        = 2000
	defaultRateLimitIdleTTL      = 5 * time.Minute
	defaultRateLimitSweepEvery   = time.Minute
	defaultRateLimitMaxEntries   = 100000
	rateLimitRetryAfterHeader    = "Retry-After"
	rateLimitRejectedMessage     = "rate limit exceeded"
	rateLimitExemptHealthPath    = "/healthz"
	rateLimitExemptReadinessPath = "/readyz"
	// rateLimitSessionCookieName mirrors the SPA session cookie owned by the
	// api package so cookie-authenticated sessions get per-session buckets.
	rateLimitSessionCookieName = "corvo_session"
)

type rateLimitConfig struct {
	rps           float64
	burst         float64
	idleTTL       time.Duration
	sweepInterval time.Duration
	maxEntries    int
	now           func() time.Time
}

type rateBucket struct {
	tokens   float64
	last     time.Time
	lastSeen time.Time
}

// rateLimiter is an in-memory token bucket limiter keyed by authenticated token
// hash or remote IP. Entries are swept periodically and the map has a hard cap
// so memory use stays bounded under arbitrary client keys.
type rateLimiter struct {
	rps           float64
	burst         float64
	idleTTL       time.Duration
	sweepInterval time.Duration
	maxEntries    int
	now           func() time.Time

	mu        sync.Mutex
	buckets   map[string]*rateBucket
	lastSweep time.Time
}

func newRateLimiter(cfg rateLimitConfig) *rateLimiter {
	rps := cfg.rps
	if !(rps > 0) || math.IsInf(rps, 0) {
		rps = defaultRateLimitRPS
	}
	burst := cfg.burst
	if !(burst > 0) {
		burst = defaultRateLimitBurst
	}
	idleTTL := cfg.idleTTL
	if idleTTL <= 0 {
		idleTTL = defaultRateLimitIdleTTL
	}
	// Idle entries must not be evicted before a full bucket would have refilled;
	// otherwise a key could reset its quota simply by pausing.
	fullRefill := time.Duration(math.Ceil(burst/rps*float64(time.Second))) * time.Nanosecond
	if idleTTL < fullRefill {
		idleTTL = fullRefill
	}
	sweepEvery := cfg.sweepInterval
	if sweepEvery <= 0 {
		sweepEvery = defaultRateLimitSweepEvery
		if half := idleTTL / 2; half > 0 && half < sweepEvery {
			sweepEvery = half
		}
	}
	maxEntries := cfg.maxEntries
	if maxEntries <= 0 {
		maxEntries = defaultRateLimitMaxEntries
	}
	nowFn := cfg.now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &rateLimiter{
		rps:           rps,
		burst:         burst,
		idleTTL:       idleTTL,
		sweepInterval: sweepEvery,
		maxEntries:    maxEntries,
		now:           nowFn,
		buckets:       make(map[string]*rateBucket),
	}
}

// allow consumes one token for key and reports whether the request is allowed.
// When denied, wait is the time until one token is available again.
func (l *rateLimiter) allow(key string) (bool, time.Duration) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.lastSweep.IsZero() {
		l.lastSweep = now
	} else if l.sweepInterval > 0 && now.Sub(l.lastSweep) >= l.sweepInterval {
		l.sweepLocked(now)
		l.lastSweep = now
	}

	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.maxEntries {
			l.sweepLocked(now)
			if len(l.buckets) >= l.maxEntries {
				l.evictOneLocked()
			}
		}
		b = &rateBucket{tokens: l.burst, last: now, lastSeen: now}
		l.buckets[key] = b
	}

	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rps)
		b.last = now
	}
	b.lastSeen = now

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	deficit := 1 - b.tokens
	waitSeconds := deficit / l.rps
	if waitSeconds <= 0 {
		waitSeconds = 1 / l.rps
	}
	wait := time.Duration(math.Ceil(waitSeconds*float64(time.Second))) * time.Nanosecond
	return false, wait
}

func (l *rateLimiter) sweepLocked(now time.Time) {
	cutoff := now.Add(-l.idleTTL)
	for key, b := range l.buckets {
		if b.lastSeen.Before(cutoff) {
			delete(l.buckets, key)
		}
	}
}

func (l *rateLimiter) evictOneLocked() {
	for key := range l.buckets {
		delete(l.buckets, key)
		return
	}
}

func rateLimitExempt(r *http.Request) bool {
	if r.Method == http.MethodOptions {
		return true
	}
	return r.URL.Path == rateLimitExemptHealthPath || r.URL.Path == rateLimitExemptReadinessPath
}

// rateLimitKey identifies the client. A syntactically valid Bearer token is
// hashed so raw credentials never live in memory; when no Bearer token is
// present a non-empty SPA session cookie is hashed instead so multiple SPA
// clients behind one address do not share an IP bucket. Otherwise the remote
// address host is used. X-Forwarded-For is deliberately ignored because it is
// client-controlled unless a trusted proxy layer is configured upstream.
func rateLimitKey(r *http.Request) string {
	if token, ok := rateLimitBearerToken(r.Header); ok {
		sum := sha256.Sum256([]byte(token))
		return "token:" + hex.EncodeToString(sum[:])
	}
	if cookie, err := r.Cookie(rateLimitSessionCookieName); err == nil && cookie.Value != "" {
		sum := sha256.Sum256([]byte(cookie.Value))
		return "session:" + hex.EncodeToString(sum[:])
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	if host == "" {
		host = "unknown"
	}
	return "ip:" + host
}

func rateLimitBearerToken(h http.Header) (string, bool) {
	values := h.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	const prefix = "Bearer "
	value := values[0]
	if !strings.HasPrefix(value, prefix) {
		return "", false
	}
	token := value[len(prefix):]
	if token == "" {
		return "", false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c <= ' ' || c == 0x7f {
			return "", false
		}
	}
	return token, true
}

func (s *server) rateLimitMiddleware(next http.Handler) http.Handler {
	if s.limiter == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rateLimitExempt(r) {
			next.ServeHTTP(w, r)
			return
		}
		allowed, wait := s.limiter.allow(rateLimitKey(r))
		if !allowed {
			if s.metrics != nil {
				s.metrics.recordRateLimitRejected()
			}
			retrySeconds := int(math.Ceil(wait.Seconds()))
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			w.Header().Set(rateLimitRetryAfterHeader, strconv.Itoa(retrySeconds))
			WriteError(w, r, apperr.RateLimited(rateLimitRejectedMessage))
			return
		}
		next.ServeHTTP(w, r)
	})
}
