package cli

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/ivangsm/corvo/internal/docssync"
)

const (
	docsUsage = `Usage: corvo docs <sync> [flags]

Subcommands:
  sync --project ID --root DIR [--apply] [--json]

Syncs Markdown/MDC documentation into Corvo project memories. Without --apply
it only reports drift (new, changed, stale_or_missing, unchanged, duplicates).
--apply creates or updates memories with skip_redaction and never archives or
deletes stale memories.
`
	docsSyncUsage = `Usage: corvo docs sync --project ID --root DIR [--apply] [--json]

Flags:
  --project ID    Corvo project ID (required)
  --root DIR      documentation root directory (default: current directory)
  --apply         create/update memories (requires admin token for skip_redaction)
  --json          print the full sync report as JSON
`
)

func (r *runner) dispatchDocs(args []string) error {
	sub, rest, err := r.subcommand("docs", args, docsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "sync":
		return r.cmdDocsSync(rest)
	default:
		return &usageError{msg: "unknown docs subcommand " + sub, usage: docsUsage}
	}
}

func (r *runner) cmdDocsSync(args []string) error {
	fs := flag.NewFlagSet("docs sync", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	root := fs.String("root", "", "documentation root directory")
	apply := fs.Bool("apply", false, "create or update memory entries")
	jsonOut := fs.Bool("json", false, "print JSON report")
	if err := parseFlags(fs, args, docsSyncUsage); err != nil {
		return err
	}
	if err := requireFlag(docsSyncUsage, "project", *project); err != nil {
		return err
	}
	if wasSet(fs, "root") && strings.TrimSpace(*root) == "" {
		return usagef(docsSyncUsage, "--root must not be blank")
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	report, err := docssync.Sync(r.ctx, cl, docssync.Options{
		ProjectID: *project,
		Root:      *root,
		Apply:     *apply,
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return r.writeJSON(report)
	}
	if _, err := io.WriteString(r.stdout, docssync.FormatText(report)); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
