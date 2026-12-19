package cli

import (
	"flag"
	"net/url"
	"strings"
)

const (
	memoriesUsage = `Usage: corvo memories <put|get|list|history|archive|restore|index> [flags]

Subcommands:
  put --project ID --key KEY (--content TEXT | --content-file PATH|-) --rationale TEXT [flags]
  get --project ID --key KEY
  list --project ID
  history --project ID --key KEY
  archive --project ID --key KEY --reason TEXT
  restore --project ID --key KEY
  index --project ID --key KEY
`
	memoriesPutUsage = `Usage: corvo memories put --project ID --key KEY (--content TEXT | --content-file PATH|-) --rationale TEXT
       [--digest TEXT] [--expected-parent-hash TEXT] [--force] [--skip-redaction] [--links JSON]
`
	memoriesGetUsage = `Usage: corvo memories get --project ID --key KEY
`
	memoriesListUsage = `Usage: corvo memories list --project ID [--limit N] [--offset N]
`
	memoriesHistoryUsage = `Usage: corvo memories history --project ID --key KEY
`
	memoriesArchiveUsage = `Usage: corvo memories archive --project ID --key KEY --reason TEXT
`
	memoriesRestoreUsage = `Usage: corvo memories restore --project ID --key KEY
`
	memoriesIndexUsage = `Usage: corvo memories index --project ID --key KEY
`
	graphUsage = `Usage: corvo graph <link|traverse|unlink> [flags]

Subcommands:
  link --project ID --from-kind K --from-ref R --to-kind K --to-ref R --relation REL --evidence E --source S
  traverse --project ID --kind K --ref R --depth N [--direction out|in|both] [--relations a,b]
  unlink --project ID --edge-id ID
`
	graphLinkUsage = `Usage: corvo graph link --project ID --from-kind K --from-ref R --to-kind K --to-ref R
       --relation REL --evidence E --source S
`
	graphTraverseUsage = `Usage: corvo graph traverse --project ID --kind K --ref R --depth N
       [--direction out|in|both] [--relations a,b]
`
	graphUnlinkUsage = `Usage: corvo graph unlink --project ID --edge-id ID
`
	searchUsage = `Usage: corvo search --project ID --query Q [--limit N] [--mode hybrid|lexical|vector] [--include-content]
`
	contextUsage = `Usage: corvo context --project ID --query Q [--budget-tokens N] [--max-snippets N]
       [--limit N] [--mode hybrid|lexical|vector]
`
)

func (r *runner) dispatchMemories(args []string) error {
	sub, rest, err := r.subcommand("memories", args, memoriesUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "put":
		return r.cmdMemoriesPut(rest)
	case "get":
		return r.cmdMemoriesGet(rest)
	case "list":
		return r.cmdMemoriesList(rest)
	case "history":
		return r.cmdMemoriesHistory(rest)
	case "archive":
		return r.cmdMemoriesArchive(rest)
	case "restore":
		return r.cmdMemoriesRestore(rest)
	case "index":
		return r.cmdMemoriesIndex(rest)
	default:
		return &usageError{msg: "unknown memories subcommand " + sub, usage: memoriesUsage}
	}
}

func (r *runner) cmdMemoriesPut(args []string) error {
	fs := flag.NewFlagSet("memories put", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	key := fs.String("key", "", "memory key")
	content := fs.String("content", "", "memory content")
	contentFile := fs.String("content-file", "", "file path or - for stdin")
	rationale := fs.String("rationale", "", "rationale")
	digest := fs.String("digest", "", "digest")
	expectedParent := fs.String("expected-parent-hash", "", "expected parent hash")
	force := fs.Bool("force", false, "force overwrite")
	skipRedaction := fs.Bool("skip-redaction", false, "store content verbatim for trusted documentation ingestion")
	linksRaw := fs.String("links", "", "links JSON array")
	if err := parseFlags(fs, args, memoriesPutUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesPutUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(memoriesPutUsage, "key", *key); err != nil {
		return err
	}
	if err := requireFlag(memoriesPutUsage, "rationale", *rationale); err != nil {
		return err
	}
	resolvedContent, err := r.resolveContent(fs, memoriesPutUsage, *content, *contentFile)
	if err != nil {
		return err
	}
	body := map[string]any{
		"key":       *key,
		"content":   resolvedContent,
		"rationale": *rationale,
	}
	if strings.TrimSpace(*digest) != "" {
		body["digest"] = *digest
	}
	if wasSet(fs, "expected-parent-hash") {
		parent := strings.TrimSpace(*expectedParent)
		if parent == "" {
			return usagef(memoriesPutUsage, "--expected-parent-hash must not be blank")
		}
		body["expected_parent_hash"] = parent
	}
	if *force {
		body["forced"] = true
	}
	if *skipRedaction {
		body["skip_redaction"] = true
	}
	if wasSet(fs, "links") {
		links, err := parseJSONObjectListFlag(memoriesPutUsage, "links", *linksRaw)
		if err != nil {
			return err
		}
		body["links"] = links
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	_, result, err := cl.StoreMemory(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(result)
}

func (r *runner) cmdMemoriesGet(args []string) error {
	fs := flag.NewFlagSet("memories get", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	key := fs.String("key", "", "memory key")
	if err := parseFlags(fs, args, memoriesGetUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesGetUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(memoriesGetUsage, "key", *key); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetMemory(r.ctx, *project, *key)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMemoriesList(args []string) error {
	fs := flag.NewFlagSet("memories list", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, memoriesListUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesListUsage, "project", *project); err != nil {
		return err
	}
	params, err := parseListPage(memoriesListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/projects/"+url.PathEscape(*project)+"/memories", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMemoriesHistory(args []string) error {
	fs := flag.NewFlagSet("memories history", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	key := fs.String("key", "", "memory key")
	if err := parseFlags(fs, args, memoriesHistoryUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesHistoryUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(memoriesHistoryUsage, "key", *key); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.MemoryHistory(r.ctx, *project, *key)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMemoriesArchive(args []string) error {
	fs := flag.NewFlagSet("memories archive", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	key := fs.String("key", "", "memory key")
	reason := fs.String("reason", "", "archive reason")
	if err := parseFlags(fs, args, memoriesArchiveUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesArchiveUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(memoriesArchiveUsage, "key", *key); err != nil {
		return err
	}
	if err := requireFlag(memoriesArchiveUsage, "reason", *reason); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ArchiveMemory(r.ctx, *project, *key, *reason)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMemoriesRestore(args []string) error {
	fs := flag.NewFlagSet("memories restore", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	key := fs.String("key", "", "memory key")
	if err := parseFlags(fs, args, memoriesRestoreUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesRestoreUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(memoriesRestoreUsage, "key", *key); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RestoreMemory(r.ctx, *project, *key)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMemoriesIndex(args []string) error {
	fs := flag.NewFlagSet("memories index", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	key := fs.String("key", "", "memory key")
	if err := parseFlags(fs, args, memoriesIndexUsage); err != nil {
		return err
	}
	if err := requireFlag(memoriesIndexUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(memoriesIndexUsage, "key", *key); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.IndexMemory(r.ctx, *project, *key)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchGraph(args []string) error {
	sub, rest, err := r.subcommand("graph", args, graphUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "link":
		return r.cmdGraphLink(rest)
	case "traverse":
		return r.cmdGraphTraverse(rest)
	case "unlink":
		return r.cmdGraphUnlink(rest)
	default:
		return &usageError{msg: "unknown graph subcommand " + sub, usage: graphUsage}
	}
}

func (r *runner) cmdGraphLink(args []string) error {
	fs := flag.NewFlagSet("graph link", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	fromKind := fs.String("from-kind", "", "source anchor kind")
	fromRef := fs.String("from-ref", "", "source anchor ref")
	toKind := fs.String("to-kind", "", "target anchor kind")
	toRef := fs.String("to-ref", "", "target anchor ref")
	relation := fs.String("relation", "", "relation")
	evidence := fs.String("evidence", "", "evidence")
	source := fs.String("source", "", "source")
	if err := parseFlags(fs, args, graphLinkUsage); err != nil {
		return err
	}
	required := []struct {
		name  string
		value string
	}{
		{"project", *project},
		{"from-kind", *fromKind},
		{"from-ref", *fromRef},
		{"to-kind", *toKind},
		{"to-ref", *toRef},
		{"relation", *relation},
		{"evidence", *evidence},
		{"source", *source},
	}
	for _, flag := range required {
		if err := requireFlag(graphLinkUsage, flag.name, flag.value); err != nil {
			return err
		}
	}
	body := map[string]any{
		"from":     map[string]any{"kind": *fromKind, "ref": *fromRef},
		"to":       map[string]any{"kind": *toKind, "ref": *toRef},
		"relation": *relation,
		"evidence": *evidence,
		"source":   *source,
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.LinkEdge(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdGraphTraverse(args []string) error {
	fs := flag.NewFlagSet("graph traverse", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	kind := fs.String("kind", "", "start anchor kind")
	ref := fs.String("ref", "", "start anchor ref")
	depth := fs.Int("depth", 0, "traversal depth (1-4)")
	direction := fs.String("direction", "both", "direction: out, in, or both")
	relations := fs.String("relations", "", "comma-separated relation filter")
	if err := parseFlags(fs, args, graphTraverseUsage); err != nil {
		return err
	}
	if err := requireFlag(graphTraverseUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(graphTraverseUsage, "kind", *kind); err != nil {
		return err
	}
	if err := requireFlag(graphTraverseUsage, "ref", *ref); err != nil {
		return err
	}
	if err := requireFlagSet(graphTraverseUsage, fs, "depth"); err != nil {
		return err
	}
	if err := parseIntFlagRange(graphTraverseUsage, "depth", *depth, 1, 4); err != nil {
		return err
	}
	dir := strings.ToLower(strings.TrimSpace(*direction))
	switch dir {
	case "out", "in", "both":
	default:
		return usagef(graphTraverseUsage, "--direction must be out, in, or both")
	}
	params := url.Values{
		"kind":      {*kind},
		"ref":       {*ref},
		"depth":     {itoa(*depth)},
		"direction": {dir},
	}
	if strings.TrimSpace(*relations) != "" {
		params.Set("relations", *relations)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.TraverseGraph(r.ctx, *project, params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdGraphUnlink(args []string) error {
	fs := flag.NewFlagSet("graph unlink", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	edgeID := fs.String("edge-id", "", "edge ID")
	if err := parseFlags(fs, args, graphUnlinkUsage); err != nil {
		return err
	}
	if err := requireFlag(graphUnlinkUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(graphUnlinkUsage, "edge-id", *edgeID); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	if err := cl.RetireEdge(r.ctx, *project, *edgeID); err != nil {
		return err
	}
	return r.writeJSON(map[string]any{"unlinked": true, "project_id": *project, "edge_id": *edgeID})
}

func validateSearchMode(usage, mode string) error {
	switch mode {
	case "", "hybrid", "lexical", "vector":
		return nil
	default:
		return usagef(usage, "--mode must be hybrid, lexical, or vector")
	}
}

func (r *runner) cmdSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	queryText := fs.String("query", "", "search query")
	limit := fs.Int("limit", 0, "result limit")
	mode := fs.String("mode", "", "search mode: hybrid, lexical, or vector")
	includeContent := fs.Bool("include-content", false, "include full chunk text in hits")
	if err := parseFlags(fs, args, searchUsage); err != nil {
		return err
	}
	if err := requireFlag(searchUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(searchUsage, "query", *queryText); err != nil {
		return err
	}
	body := map[string]any{"query": *queryText}
	if wasSet(fs, "limit") {
		if *limit <= 0 {
			return usagef(searchUsage, "--limit must be positive")
		}
		body["limit"] = *limit
	}
	if strings.TrimSpace(*mode) != "" {
		if err := validateSearchMode(searchUsage, *mode); err != nil {
			return err
		}
		body["mode"] = *mode
	}
	if *includeContent {
		body["include_content"] = true
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.Search(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdContext(args []string) error {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	queryText := fs.String("query", "", "search query")
	budgetTokens := fs.Int("budget-tokens", 0, "token budget")
	maxSnippets := fs.Int("max-snippets", 0, "maximum snippets")
	limit := fs.Int("limit", 0, "result limit")
	mode := fs.String("mode", "", "search mode: hybrid, lexical, or vector")
	if err := parseFlags(fs, args, contextUsage); err != nil {
		return err
	}
	if err := requireFlag(contextUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(contextUsage, "query", *queryText); err != nil {
		return err
	}
	body := map[string]any{"query": *queryText}
	if wasSet(fs, "budget-tokens") {
		if *budgetTokens < 0 {
			return usagef(contextUsage, "--budget-tokens must not be negative")
		}
		body["budget_tokens"] = *budgetTokens
	}
	if wasSet(fs, "max-snippets") {
		if *maxSnippets < 0 {
			return usagef(contextUsage, "--max-snippets must not be negative")
		}
		body["max_snippets"] = *maxSnippets
	}
	if wasSet(fs, "limit") {
		if *limit <= 0 {
			return usagef(contextUsage, "--limit must be positive")
		}
		body["limit"] = *limit
	}
	if strings.TrimSpace(*mode) != "" {
		if err := validateSearchMode(contextUsage, *mode); err != nil {
			return err
		}
		body["mode"] = *mode
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.Context(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
