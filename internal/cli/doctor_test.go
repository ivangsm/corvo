package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const doctorTokenSecret = "doctor-secret-token"

type doctorRequest struct {
	Method string
	Path   string
	Query  string
	Auth   string
}

func newDoctorServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, func() []doctorRequest) {
	t.Helper()
	var mu sync.Mutex
	var requests []doctorRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, doctorRequest{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Auth:   r.Header.Get("Authorization"),
		})
		mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []doctorRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]doctorRequest, len(requests))
		copy(out, requests)
		return out
	}
}

func decodeDoctorResult(t *testing.T, stdout string) doctorResult {
	t.Helper()
	var res doctorResult
	if err := json.Unmarshal([]byte(stdout), &res); err != nil {
		t.Fatalf("decode doctor JSON: %v; stdout=%q", err, stdout)
	}
	return res
}

func doctorCheckNames(checks []doctorCheck) []string {
	names := make([]string, len(checks))
	for i, check := range checks {
		names[i] = check.Name
	}
	return names
}

func assertNoDoctorTokenLeak(t *testing.T, res cliResult, token string) {
	t.Helper()
	if token != "" && strings.Contains(res.stdout+res.stderr, token) {
		t.Fatalf("configured token leaked: stdout=%q stderr=%q", res.stdout, res.stderr)
	}
}

func TestDoctorHealthyWithToken(t *testing.T) {
	srv, requests := newDoctorServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		switch r.URL.Path {
		case "/healthz":
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("/healthz Authorization = %q, want none", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/readyz":
			if got := r.Header.Get("Authorization"); got != "" {
				t.Errorf("/readyz Authorization = %q, want none", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"ready"}`)
		case "/v1/me":
			if got := r.Header.Get("Authorization"); got != "Bearer "+doctorTokenSecret {
				t.Errorf("/v1/me Authorization = %q, want bearer token", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"principal":{"id":"prn_1"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	res := runCLI(t, []string{"doctor"}, "", map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": doctorTokenSecret,
	})
	if res.code != ExitOK {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitOK, res.stdout, res.stderr)
	}
	if res.stderr != "" {
		t.Fatalf("stderr = %q, want empty", res.stderr)
	}
	assertNoDoctorTokenLeak(t, res, doctorTokenSecret)

	got := decodeDoctorResult(t, res.stdout)
	if !got.Healthy {
		t.Fatalf("healthy = false, want true; stdout=%q", res.stdout)
	}
	if names := doctorCheckNames(got.Checks); len(names) != 3 || names[0] != "health" || names[1] != "ready" || names[2] != "auth" {
		t.Fatalf("check names = %v, want [health ready auth]", names)
	}
	for _, check := range got.Checks {
		if !check.OK || check.Status != "ok" || check.HTTPStatus != http.StatusOK {
			t.Fatalf("check %+v, want ok status/http 200", check)
		}
		if check.LatencyMS < 0 {
			t.Fatalf("check %s latency_ms = %d, want >= 0", check.Name, check.LatencyMS)
		}
		if check.Error != "" {
			t.Fatalf("check %s error = %q, want empty", check.Name, check.Error)
		}
	}

	reqs := requests()
	if len(reqs) != 3 {
		t.Fatalf("requests = %+v, want 3", reqs)
	}
	wantPaths := []string{"/healthz", "/readyz", "/v1/me"}
	for i, req := range reqs {
		if req.Method != http.MethodGet || req.Path != wantPaths[i] || req.Query != "" {
			t.Fatalf("request %d = %+v, want GET %s without query", i, req, wantPaths[i])
		}
		if i < 2 && req.Auth != "" {
			t.Fatalf("request %s sent Authorization %q, want none", req.Path, req.Auth)
		}
		if i == 2 && req.Auth != "Bearer "+doctorTokenSecret {
			t.Fatalf("request /v1/me Authorization = %q, want bearer token", req.Auth)
		}
	}
}

func TestDoctorHealthyWithoutToken(t *testing.T) {
	srv, requests := newDoctorServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("request %s sent Authorization %q, want none", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/healthz":
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/readyz":
			_, _ = io.WriteString(w, `{"status":"ready"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	for name, env := range map[string]map[string]string{
		"unset": {"CORVO_URL": srv.URL},
		"blank": {"CORVO_URL": srv.URL, "CORVO_TOKEN": "   "},
	} {
		t.Run(name, func(t *testing.T) {
			before := len(requests())
			res := runCLI(t, []string{"doctor"}, "", env)
			if res.code != ExitOK {
				t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitOK, res.stdout, res.stderr)
			}
			if res.stderr != "" {
				t.Fatalf("stderr = %q, want empty", res.stderr)
			}
			got := decodeDoctorResult(t, res.stdout)
			if !got.Healthy {
				t.Fatalf("healthy = false, want true; stdout=%q", res.stdout)
			}
			if names := doctorCheckNames(got.Checks); len(names) != 2 || names[0] != "health" || names[1] != "ready" {
				t.Fatalf("check names = %v, want [health ready]", names)
			}
			for _, check := range got.Checks {
				if !check.OK || check.Status != "ok" || check.LatencyMS < 0 {
					t.Fatalf("check %+v, want ok", check)
				}
			}
			reqs := requests()[before:]
			if len(reqs) != 2 {
				t.Fatalf("requests = %+v, want 2", reqs)
			}
			if reqs[0].Path != "/healthz" || reqs[1].Path != "/readyz" {
				t.Fatalf("request paths = [%s %s], want [/healthz /readyz]", reqs[0].Path, reqs[1].Path)
			}
		})
	}
}

func TestDoctorAuthUnauthorizedExits1(t *testing.T) {
	srv, requests := newDoctorServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/healthz":
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/readyz":
			_, _ = io.WriteString(w, `{"status":"ready"}`)
		case "/v1/me":
			if r.Header.Get("Authorization") != "Bearer "+doctorTokenSecret {
				t.Errorf("/v1/me Authorization = %q, want bearer token", r.Header.Get("Authorization"))
			}
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"invalid or expired token","details":{},"retryable":false,"request_id":"req_auth_1"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	res := runCLI(t, []string{"doctor"}, "", map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": doctorTokenSecret,
	})
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitRuntime, res.stdout, res.stderr)
	}
	if res.stderr != "" {
		t.Fatalf("stderr = %q, want empty", res.stderr)
	}
	assertNoDoctorTokenLeak(t, res, doctorTokenSecret)

	got := decodeDoctorResult(t, res.stdout)
	if got.Healthy {
		t.Fatalf("healthy = true, want false; stdout=%q", res.stdout)
	}
	if names := doctorCheckNames(got.Checks); len(names) != 3 || names[0] != "health" || names[1] != "ready" || names[2] != "auth" {
		t.Fatalf("check names = %v, want [health ready auth]", names)
	}
	if !got.Checks[0].OK || !got.Checks[1].OK {
		t.Fatalf("health/ready checks failed: %+v", got.Checks[:2])
	}
	auth := got.Checks[2]
	if auth.OK || auth.Status != "failed" || auth.HTTPStatus != http.StatusUnauthorized {
		t.Fatalf("auth check = %+v, want failed with http_status 401", auth)
	}
	if !strings.Contains(auth.Error, "unauthorized") || !strings.Contains(auth.Error, "401") {
		t.Fatalf("auth error = %q, want safe API error with 401", auth.Error)
	}
	if len(requests()) != 3 {
		t.Fatalf("requests = %+v, want all 3 checks executed", requests())
	}
}

func TestDoctorFailureContinuesAndSanitizes(t *testing.T) {
	const rawBody = "upstream exploded super-secret-body"
	srv, requests := newDoctorServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, rawBody)
		case "/readyz":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":{"code":"unavailable","message":"service unavailable","details":{},"retryable":true,"request_id":"req_ready_1"}}`)
		case "/v1/me":
			if r.Header.Get("Authorization") != "Bearer "+doctorTokenSecret {
				t.Errorf("/v1/me Authorization = %q, want bearer token", r.Header.Get("Authorization"))
			}
			// A hostile/buggy server echoes the token; doctor must redact it.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"rejected `+doctorTokenSecret+`","details":{},"retryable":false,"request_id":"req_me_1"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	res := runCLI(t, []string{"doctor"}, "", map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": doctorTokenSecret,
	})
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitRuntime, res.stdout, res.stderr)
	}
	assertNoDoctorTokenLeak(t, res, doctorTokenSecret)

	got := decodeDoctorResult(t, res.stdout)
	if got.Healthy {
		t.Fatalf("healthy = true, want false")
	}
	if len(got.Checks) != 3 {
		t.Fatalf("checks = %+v, want 3", got.Checks)
	}
	health, ready, auth := got.Checks[0], got.Checks[1], got.Checks[2]
	if health.OK || health.HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("health = %+v, want failed http 500", health)
	}
	if strings.Contains(health.Error, rawBody) || strings.Contains(res.stdout, rawBody) {
		t.Fatalf("raw error body leaked: %+v", health)
	}
	if !strings.Contains(health.Error, "500") {
		t.Fatalf("health error = %q, want status 500 detail", health.Error)
	}
	if ready.OK || ready.HTTPStatus != http.StatusServiceUnavailable || !strings.Contains(ready.Error, "unavailable") {
		t.Fatalf("ready = %+v, want failed unavailable 503", ready)
	}
	if auth.OK || auth.HTTPStatus != http.StatusUnauthorized || !strings.Contains(auth.Error, "[redacted]") {
		t.Fatalf("auth = %+v, want failed redacted 401", auth)
	}
	if len(requests()) != 3 {
		t.Fatalf("requests = %+v, want all checks executed despite failures", requests())
	}
}

func TestDoctorConnectionErrorsExit1(t *testing.T) {
	srv, _ := newDoctorServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	closedURL := srv.URL
	srv.Close()

	res := runCLI(t, []string{"doctor"}, "", map[string]string{
		"CORVO_URL":   closedURL,
		"CORVO_TOKEN": doctorTokenSecret,
	})
	if res.code != ExitRuntime {
		t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitRuntime, res.stdout, res.stderr)
	}
	if res.stderr != "" {
		t.Fatalf("stderr = %q, want empty", res.stderr)
	}
	assertNoDoctorTokenLeak(t, res, doctorTokenSecret)
	got := decodeDoctorResult(t, res.stdout)
	if got.Healthy {
		t.Fatalf("healthy = true, want false")
	}
	if names := doctorCheckNames(got.Checks); len(names) != 3 || names[0] != "health" || names[1] != "ready" || names[2] != "auth" {
		t.Fatalf("check names = %v, want [health ready auth]", names)
	}
	for _, check := range got.Checks {
		if check.OK || check.Status != "failed" || check.HTTPStatus != 0 || check.LatencyMS < 0 {
			t.Fatalf("check = %+v, want failed without HTTP status", check)
		}
		if check.Error == "" {
			t.Fatalf("check %s error is empty", check.Name)
		}
	}
}

func TestDoctorUsageAndConfigErrorsExit2(t *testing.T) {
	srv, called := newUncalledServer(t)
	env := map[string]string{
		"CORVO_URL":   srv.URL,
		"CORVO_TOKEN": doctorTokenSecret,
	}
	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{name: "extra argument", args: []string{"doctor", "extra"}, env: env},
		{name: "unknown flag", args: []string{"doctor", "--bogus"}, env: env},
		{name: "invalid URL", args: []string{"doctor"}, env: map[string]string{
			"CORVO_URL":   "ftp://example.com",
			"CORVO_TOKEN": doctorTokenSecret,
		}},
		{name: "URL with userinfo", args: []string{"doctor"}, env: map[string]string{
			"CORVO_URL":   "http://user:pass@example.com",
			"CORVO_TOKEN": doctorTokenSecret,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runCLI(t, tc.args, "", tc.env)
			if res.code != ExitUsage {
				t.Fatalf("exit code = %d, want %d; stdout=%q stderr=%q", res.code, ExitUsage, res.stdout, res.stderr)
			}
			if res.stdout != "" {
				t.Fatalf("stdout = %q, want empty", res.stdout)
			}
			if res.stderr == "" {
				t.Fatalf("stderr empty, want usage/config error")
			}
			assertNoDoctorTokenLeak(t, res, doctorTokenSecret)
		})
	}
	if called.Load() {
		t.Fatalf("usage/config errors must not contact the API")
	}
}
