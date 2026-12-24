// Package cli implements the Corvo command-line client as a testable command
// runner over the typed HTTP client.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/client"
)

// Exit codes returned by Run.
const (
	ExitOK      = 0
	ExitRuntime = 1 // API or runtime error
	ExitUsage   = 2 // usage or configuration error
)

const rootUsage = `Usage: corvo <command> [subcommand] [flags]

Commands:
  doctor
  health
  ready
  backup
  bootstrap --organization NAME --owner NAME --email EMAIL
  me
  workspaces create|list
  projects create|list
  principals create|list
  tokens issue|revoke|list
  memories put|get|list|history|archive|restore|index
  docs sync --project ID --root DIR [--apply] [--json]
  setup opencode [flags]
  init [--root DIR] [--workspace ID|NAME] [--name NAME] [--skip-docs]
  code status|warm
  graph link|traverse|unlink
  search --project ID --query Q [--limit N] [--mode hybrid|lexical|vector]
  context --project ID --query Q [flags]
  context-bundle --project ID [flags]
  audit list|verify
  outbox list [flags]
  workflow set|get
  tasks create|list|get|claim|renew|transition|handoff
  time add|start|stop
  stats --project ID
  instructions create|update|effective|ack
  conflicts open|resolve|list
  confirmations request|decide|review|queue|pending
  captures record|list
  feedback record
  mistakes record|status
  lessons propose|review|active|retire|proposed

Environment:
  CORVO_URL              API base URL (default http://127.0.0.1:8080)
  CORVO_TOKEN            Bearer token for API commands
  CORVO_BOOTSTRAP_TOKEN  Bootstrap token used only by the bootstrap command
`

type helpRequest struct {
	usage string
}

func (e *helpRequest) Error() string {
	return "help requested"
}

type usageError struct {
	msg   string
	usage string
}

func (e *usageError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

type runner struct {
	ctx     context.Context
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
	getenv  func(string) string
	fileEnv map[string]string
	cwd     string
}

// Run executes the corvo CLI with the given arguments and returns the process
// exit code: 0 on success (including explicit help output), 1 for API or
// runtime errors, and 2 for usage or configuration errors (including
// missing/blank tokens).
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	r := &runner{
		ctx:     ctx,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderr,
		getenv:  getenv,
		fileEnv: loadOpenCodeEnv(getenv),
	}
	err := r.dispatch(args)
	if err == nil {
		return ExitOK
	}
	var hr *helpRequest
	if errors.As(err, &hr) {
		if hr.usage != "" {
			fmt.Fprint(r.stdout, hr.usage)
			if !strings.HasSuffix(hr.usage, "\n") {
				fmt.Fprintln(r.stdout)
			}
		}
		return ExitOK
	}
	var ue *usageError
	if errors.As(err, &ue) {
		if ue.msg != "" {
			fmt.Fprintf(r.stderr, "corvo: %s\n", ue.msg)
		}
		if ue.usage != "" {
			fmt.Fprint(r.stderr, ue.usage)
			if !strings.HasSuffix(ue.usage, "\n") {
				fmt.Fprintln(r.stderr)
			}
		}
		return ExitUsage
	}
	var ee *exitError
	if errors.As(err, &ee) {
		if ee.msg != "" {
			fmt.Fprintf(r.stderr, "corvo: %s\n", ee.msg)
		}
		return ee.code
	}
	fmt.Fprintf(r.stderr, "corvo: %v\n", err)
	return ExitRuntime
}

func (r *runner) dispatch(args []string) error {
	if len(args) == 0 {
		return &usageError{usage: rootUsage}
	}
	cmd := args[0]
	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		return &helpRequest{usage: rootUsage}
	}
	rest := args[1:]
	switch cmd {
	case "doctor":
		return r.cmdDoctor(rest)
	case "health":
		return r.cmdHealth(rest)
	case "ready":
		return r.cmdReady(rest)
	case "bootstrap":
		return r.cmdBootstrap(rest)
	case "me":
		return r.cmdMe(rest)
	case "backup":
		return r.cmdBackup(rest)
	case "workspaces":
		return r.dispatchWorkspaces(rest)
	case "projects":
		return r.dispatchProjects(rest)
	case "principals":
		return r.dispatchPrincipals(rest)
	case "tokens":
		return r.dispatchTokens(rest)
	case "memories":
		return r.dispatchMemories(rest)
	case "docs":
		return r.dispatchDocs(rest)
	case "setup":
		return r.dispatchSetup(rest)
	case "init":
		return r.cmdInit(rest)
	case "code":
		return r.dispatchCode(rest)
	case "graph":
		return r.dispatchGraph(rest)
	case "search":
		return r.cmdSearch(rest)
	case "context":
		return r.cmdContext(rest)
	case "context-bundle":
		return r.cmdContextBundle(rest)
	case "audit":
		return r.dispatchAudit(rest)
	case "outbox":
		return r.dispatchOutbox(rest)
	case "workflow":
		return r.dispatchWorkflow(rest)
	case "tasks":
		return r.dispatchTasks(rest)
	case "time":
		return r.dispatchTime(rest)
	case "stats":
		return r.cmdStats(rest)
	case "instructions":
		return r.dispatchInstructions(rest)
	case "conflicts":
		return r.dispatchConflicts(rest)
	case "confirmations":
		return r.dispatchConfirmations(rest)
	case "captures":
		return r.dispatchCaptures(rest)
	case "feedback":
		return r.dispatchFeedback(rest)
	case "mistakes":
		return r.dispatchMistakes(rest)
	case "lessons":
		return r.dispatchLessons(rest)
	default:
		return &usageError{msg: fmt.Sprintf("unknown command %q", cmd), usage: rootUsage}
	}
}

func parseFlags(fs *flag.FlagSet, args []string, usage string) error {
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return &helpRequest{usage: usage}
		}
		return &usageError{msg: err.Error(), usage: usage}
	}
	if fs.NArg() > 0 {
		return &usageError{msg: "unexpected argument: " + fs.Arg(0), usage: usage}
	}
	return nil
}

func wasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func usagef(usage, format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...), usage: usage}
}

func requireFlag(usage, name, value string) error {
	if strings.TrimSpace(value) == "" {
		return usagef(usage, "missing required flag --%s", name)
	}
	return nil
}

func requireFlagSet(usage string, fs *flag.FlagSet, name string) error {
	if !wasSet(fs, name) {
		return usagef(usage, "missing required flag --%s", name)
	}
	return nil
}

type stringList []string

func (s *stringList) String() string {
	return strings.Join(*s, ",")
}

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func (r *runner) env(name string) string {
	if value := strings.TrimSpace(r.getenv(name)); value != "" {
		return value
	}
	if r.fileEnv != nil {
		return strings.TrimSpace(r.fileEnv[name])
	}
	return ""
}

func (r *runner) baseURL() string {
	if v := r.env("CORVO_URL"); v != "" {
		return v
	}
	return client.DefaultBaseURL
}

func (r *runner) newAPIClient(requireToken bool) (*client.Client, error) {
	var token string
	if requireToken {
		token = r.env("CORVO_TOKEN")
		if token == "" {
			return nil, &usageError{msg: "CORVO_TOKEN is required for this command; set it to an API token"}
		}
	}
	cl, err := client.New(client.Config{
		BaseURL: r.baseURL(),
		Token:   token,
	})
	if err != nil {
		return nil, &usageError{msg: fmt.Sprintf("invalid CORVO_URL: %v", err)}
	}
	return cl, nil
}

func (r *runner) newBootstrapClient() (*client.Client, error) {
	bootstrapToken := r.env("CORVO_BOOTSTRAP_TOKEN")
	if bootstrapToken == "" {
		return nil, &usageError{msg: "CORVO_BOOTSTRAP_TOKEN is required for the bootstrap command"}
	}
	cl, err := client.New(client.Config{
		BaseURL:        r.baseURL(),
		BootstrapToken: bootstrapToken,
	})
	if err != nil {
		return nil, &usageError{msg: fmt.Sprintf("invalid CORVO_URL: %v", err)}
	}
	return cl, nil
}

func (r *runner) writeJSON(v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode output: %w", err)
	}
	raw = append(raw, '\n')
	if _, err := r.stdout.Write(raw); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

func parseTimestamp(usage, name, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", usagef(usage, "--%s must not be blank", name)
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return "", usagef(usage, "--%s must be an RFC3339 timestamp", name)
	}
	return parsed.Format(time.RFC3339Nano), nil
}

func parseJSONObjectFlag(usage, name, raw string) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, usagef(usage, "invalid --%s JSON: %v", name, err)
	}
	if out == nil {
		return nil, usagef(usage, "--%s must be a JSON object", name)
	}
	return out, nil
}

func parseJSONObjectBytes(usage, name string, raw []byte) (map[string]any, error) {
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, usagef(usage, "invalid %s JSON: %v", name, err)
	}
	if out == nil {
		return nil, usagef(usage, "%s must be a JSON object", name)
	}
	return out, nil
}

func parseJSONObjectListFlag(usage, name, raw string) ([]map[string]any, error) {
	var out []map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, usagef(usage, "invalid --%s JSON: %v", name, err)
	}
	if out == nil {
		return nil, usagef(usage, "--%s must be a JSON array of objects", name)
	}
	return out, nil
}

func (r *runner) readPathOrStdin(path string) ([]byte, error) {
	if path == "-" {
		raw, err := io.ReadAll(r.stdin)
		if err != nil {
			return nil, fmt.Errorf("read stdin: %w", err)
		}
		return raw, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read file %q: %w", path, err)
	}
	return raw, nil
}

func (r *runner) resolveContent(fs *flag.FlagSet, usage, content, contentFile string) (string, error) {
	hasContent := wasSet(fs, "content")
	hasFile := wasSet(fs, "content-file")
	switch {
	case hasContent && hasFile:
		return "", usagef(usage, "use only one of --content or --content-file")
	case !hasContent && !hasFile:
		return "", usagef(usage, "one of --content or --content-file is required")
	case hasContent:
		return content, nil
	default:
		if strings.TrimSpace(contentFile) == "" {
			return "", usagef(usage, "--content-file must not be blank")
		}
		raw, err := r.readPathOrStdin(contentFile)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
}

func (r *runner) subcommand(group string, args []string, usage string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, &usageError{usage: usage}
	}
	sub := args[0]
	if sub == "-h" || sub == "--help" || sub == "help" {
		return "", nil, &helpRequest{usage: usage}
	}
	return sub, args[1:], nil
}

func parseIntFlagRange(usage, name string, value, min, max int) error {
	if value < min || (max >= 0 && value > max) {
		if max >= 0 {
			return usagef(usage, "--%s must be between %d and %d", name, min, max)
		}
		return usagef(usage, "--%s must be at least %d", name, min)
	}
	return nil
}

func queryValues(pairs ...string) url.Values {
	values := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if strings.TrimSpace(pairs[i+1]) != "" {
			values.Set(pairs[i], pairs[i+1])
		}
	}
	return values
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
