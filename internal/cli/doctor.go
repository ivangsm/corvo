package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/client"
)

const doctorUsage = `Usage: corvo doctor

Runs read-only operational diagnostics against the Corvo API:
GET /healthz, GET /readyz, and, when CORVO_TOKEN is set, GET /v1/me.
Outputs one JSON object and exits 0 when healthy, 1 when any check fails,
and 2 on usage or configuration errors. Requires no token for health/ready.
`

const maxDoctorErrorLen = 300

type doctorCheck struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
}

type doctorResult struct {
	Healthy bool          `json:"healthy"`
	Checks  []doctorCheck `json:"checks"`
}

// cmdDoctor runs health, readiness, and optional authenticated checks. The
// auth check is omitted when CORVO_TOKEN is unset or blank; when configured it
// is required and uses a separate client so Authorization is sent only to
// GET /v1/me.
func (r *runner) cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	if err := parseFlags(fs, args, doctorUsage); err != nil {
		return err
	}
	cl, err := r.newAPIClient(false)
	if err != nil {
		return err
	}
	token := r.env("CORVO_TOKEN")

	checks := make([]doctorCheck, 0, 3)
	checks = append(checks, r.doctorCheck("health", token, func(ctx context.Context) error {
		_, err := cl.Health(ctx)
		return err
	}))
	checks = append(checks, r.doctorCheck("ready", token, func(ctx context.Context) error {
		_, err := cl.Ready(ctx)
		return err
	}))
	if token != "" {
		authClient, err := client.New(client.Config{
			BaseURL: r.baseURL(),
			Token:   token,
		})
		if err != nil {
			return &usageError{msg: fmt.Sprintf("invalid CORVO_URL: %v", err)}
		}
		checks = append(checks, r.doctorCheck("auth", token, func(ctx context.Context) error {
			_, err := authClient.Me(ctx)
			return err
		}))
	}

	healthy := true
	for _, check := range checks {
		if !check.OK {
			healthy = false
			break
		}
	}
	if err := r.writeJSON(doctorResult{Healthy: healthy, Checks: checks}); err != nil {
		return err
	}
	if !healthy {
		return &exitError{code: ExitRuntime}
	}
	return nil
}

func (r *runner) doctorCheck(name, token string, call func(context.Context) error) doctorCheck {
	start := time.Now()
	err := call(r.ctx)
	check := doctorCheck{
		Name:      name,
		LatencyMS: time.Since(start).Milliseconds(),
	}
	if err == nil {
		check.OK = true
		check.Status = "ok"
		check.HTTPStatus = 200
		return check
	}
	check.Status = "failed"
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		check.HTTPStatus = apiErr.StatusCode
	}
	check.Error = safeDoctorError(err, token)
	return check
}

func safeDoctorError(err error, token string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "[redacted]")
	}
	if len(msg) > maxDoctorErrorLen {
		msg = msg[:maxDoctorErrorLen] + "..."
	}
	return msg
}
