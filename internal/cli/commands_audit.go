package cli

import (
	"flag"
	"net/url"
	"strings"

	"github.com/ivangsm/corvo/internal/contextpack"
)

const (
	contextBundleUsage = `Usage: corvo context-bundle --project ID [--query TEXT] [--budget-tokens N]
       [--max-memory-snippets N] [--response-format full|compact]
`
	auditUsage = `Usage: corvo audit <list|verify> [flags]

Subcommands:
  list --project ID [--limit N] [--after-seq N]
  verify --project ID
`
	auditListUsage = `Usage: corvo audit list --project ID [--limit N] [--after-seq N]
`
	auditVerifyUsage = `Usage: corvo audit verify --project ID
`
	outboxUsage = `Usage: corvo outbox <list> [flags]

Subcommands:
  list [--after-sequence N] [--limit N] [--project ID]
`
	outboxListUsage = `Usage: corvo outbox list [--after-sequence N] [--limit N] [--project ID]
`
)

func (r *runner) dispatchAudit(args []string) error {
	sub, rest, err := r.subcommand("audit", args, auditUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		return r.cmdAuditList(rest)
	case "verify":
		return r.cmdAuditVerify(rest)
	default:
		return &usageError{msg: "unknown audit subcommand " + sub, usage: auditUsage}
	}
}

func (r *runner) dispatchOutbox(args []string) error {
	sub, rest, err := r.subcommand("outbox", args, outboxUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		return r.cmdOutboxList(rest)
	default:
		return &usageError{msg: "unknown outbox subcommand " + sub, usage: outboxUsage}
	}
}

func (r *runner) cmdContextBundle(args []string) error {
	fs := flag.NewFlagSet("context-bundle", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	queryText := fs.String("query", "", "search query")
	budgetTokens := fs.Int("budget-tokens", 0, "token budget")
	maxMemorySnippets := fs.Int("max-memory-snippets", 0, "maximum memory snippets")
	responseFormat := fs.String("response-format", "", "response format: full or compact")
	if err := parseFlags(fs, args, contextBundleUsage); err != nil {
		return err
	}
	if err := requireFlag(contextBundleUsage, "project", *project); err != nil {
		return err
	}
	body := map[string]any{}
	if wasSet(fs, "query") {
		body["query"] = *queryText
	}
	if wasSet(fs, "budget-tokens") {
		if *budgetTokens < 0 {
			return usagef(contextBundleUsage, "--budget-tokens must not be negative")
		}
		body["budget_tokens"] = *budgetTokens
	}
	if wasSet(fs, "max-memory-snippets") {
		if *maxMemorySnippets < 0 {
			return usagef(contextBundleUsage, "--max-memory-snippets must not be negative")
		}
		body["max_memory_snippets"] = *maxMemorySnippets
	}
	if wasSet(fs, "response-format") {
		format := contextpack.ResponseFormat(*responseFormat)
		if format != contextpack.ResponseFormatFull && format != contextpack.ResponseFormatCompact {
			return usagef(contextBundleUsage, "--response-format must be one of full or compact")
		}
		body["response_format"] = string(format)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ContextBundle(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdAuditList(args []string) error {
	fs := flag.NewFlagSet("audit list", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	afterSeq := fs.Int("after-seq", 0, "after chain sequence")
	if err := parseFlags(fs, args, auditListUsage); err != nil {
		return err
	}
	if err := requireFlag(auditListUsage, "project", *project); err != nil {
		return err
	}
	params := url.Values{}
	if wasSet(fs, "limit") {
		if err := parseIntFlagRange(auditListUsage, "limit", *limit, 1, 200); err != nil {
			return err
		}
		params.Set("limit", itoa(*limit))
	}
	if wasSet(fs, "after-seq") {
		if err := parseIntFlagRange(auditListUsage, "after-seq", *afterSeq, 0, -1); err != nil {
			return err
		}
		params.Set("after_seq", itoa(*afterSeq))
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ListAudit(r.ctx, *project, params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdAuditVerify(args []string) error {
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	if err := parseFlags(fs, args, auditVerifyUsage); err != nil {
		return err
	}
	if err := requireFlag(auditVerifyUsage, "project", *project); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.VerifyAudit(r.ctx, *project)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdOutboxList(args []string) error {
	fs := flag.NewFlagSet("outbox list", flag.ContinueOnError)
	afterSequence := fs.Int("after-sequence", 0, "after sequence")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	project := fs.String("project", "", "project ID filter")
	if err := parseFlags(fs, args, outboxListUsage); err != nil {
		return err
	}
	params := url.Values{}
	if wasSet(fs, "after-sequence") {
		if err := parseIntFlagRange(outboxListUsage, "after-sequence", *afterSequence, 0, -1); err != nil {
			return err
		}
		params.Set("after_sequence", itoa(*afterSequence))
	}
	if wasSet(fs, "limit") {
		if err := parseIntFlagRange(outboxListUsage, "limit", *limit, 1, 200); err != nil {
			return err
		}
		params.Set("limit", itoa(*limit))
	}
	if strings.TrimSpace(*project) != "" {
		params.Set("project_id", *project)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ListOutbox(r.ctx, params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
