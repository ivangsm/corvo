package cli

import (
	"flag"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/agentmeta"
	"github.com/ivangsm/corvo/internal/client"
	"github.com/ivangsm/corvo/internal/events"
)

const (
	healthUsage = `Usage: corvo health

Checks API liveness (GET /healthz). Requires no token.
`
	readyUsage = `Usage: corvo ready

Checks API readiness (GET /readyz). Requires no token.
`
	bootstrapUsage = `Usage: corvo bootstrap --organization NAME --owner NAME --email EMAIL

Provisions the initial organization and owner. Single-use: succeeds only once, when no organization exists yet.
`
	meUsage = `Usage: corvo me

Returns the authenticated principal (GET /v1/me).
`
	workspacesUsage = `Usage: corvo workspaces <create|list> [flags]

Subcommands:
  create --name NAME
  list [--limit N]
`
	workspacesCreateUsage = `Usage: corvo workspaces create --name NAME
`
	workspacesListUsage = `Usage: corvo workspaces list [--limit N] [--offset N]
`
	projectsUsage = `Usage: corvo projects <create|list|current> [flags]

Subcommands:
  create --workspace ID --name NAME [--description TEXT]
  list [--workspace ID]
  current [--cwd DIR] [--id-only]
`
	projectsCreateUsage = `Usage: corvo projects create --workspace ID --name NAME [--description TEXT]
`
	projectsListUsage = `Usage: corvo projects list [--workspace ID] [--limit N] [--offset N]
`
	projectsCurrentUsage = `Usage: corvo projects current [--cwd DIR] [--id-only]

Resolves the active project ID using: explicit CORVO_PROJECT_ID environment,
nearest .corvo/project.json, then the global opencode.env fallback.
`
	principalsUsage = `Usage: corvo principals <create|list> [flags]

Subcommands:
  create --kind human|agent --name NAME [flags]
  list [--limit N]
`
	principalsCreateUsage = `Usage: corvo principals create --kind human|agent --name NAME [--email EMAIL] [--role ROLE]
       [--provider P] [--model M] [--model-version V] [--reasoning-mode R]
       [--reasoning-effort E] [--temperature F] [--top-p F] [--harness H]
       [--harness-version V] [--client-version V] [--prompt-template-id ID]
       [--session-id ID] [--run-id ID] [--execution-mode MODE] [--metadata JSON]

Agent-only flags: --provider (required for agent), --model (required for agent),
and the optional metadata flags --model-version, --reasoning-mode,
--reasoning-effort, --temperature [0,2], --top-p (0,1], --harness,
--harness-version, --client-version, --prompt-template-id, --session-id,
--run-id, --execution-mode, and --metadata (JSON object of string values).
`
	principalsListUsage = `Usage: corvo principals list [--limit N] [--offset N]
`
	tokensUsage = `Usage: corvo tokens <issue|update|revoke|list> [flags]

Subcommands:
  issue --principal ID --label LABEL [--expires-at RFC3339] [--scope TYPE:ID:ACCESS]...
  update --token-id ID [--scope TYPE:ID:ACCESS]... | --clear
  revoke --token-id ID
  list [--limit N]
`
	tokensIssueUsage = `Usage: corvo tokens issue --principal ID --label LABEL [--expires-at RFC3339] [--scope TYPE:ID:ACCESS]...

Scopes restrict the token to workspaces or projects. TYPE is workspace or
project, ID is wsp_... or prj_..., ACCESS is read or write (write includes
read). Omit --scope for a legacy organization-wide token.
`
	tokensUpdateUsage = `Usage: corvo tokens update --token-id ID [--scope TYPE:ID:ACCESS]... | --clear

Replaces the token's scopes. Use --clear to remove all scopes (organization-wide).
`
	tokensRevokeUsage = `Usage: corvo tokens revoke --token-id ID
`
	tokensListUsage = `Usage: corvo tokens list [--limit N] [--offset N]
`
)

func parseListLimit(usage string, fs *flag.FlagSet, limit int) (url.Values, error) {
	params := url.Values{}
	if !wasSet(fs, "limit") {
		return params, nil
	}
	if err := parseIntFlagRange(usage, "limit", limit, 1, 200); err != nil {
		return nil, err
	}
	params.Set("limit", itoa(limit))
	return params, nil
}

func parseListPage(usage string, fs *flag.FlagSet, limit, offset int) (url.Values, error) {
	params, err := parseListLimit(usage, fs, limit)
	if err != nil {
		return nil, err
	}
	if wasSet(fs, "offset") {
		if offset < 0 {
			return nil, usagef(usage, "--offset must not be negative")
		}
		params.Set("offset", itoa(offset))
	}
	return params, nil
}

func parseMetadataFlag(usage, raw string) (map[string]string, error) {
	obj, err := parseJSONObjectFlag(usage, "metadata", raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(obj))
	for key, value := range obj {
		str, ok := value.(string)
		if !ok {
			return nil, usagef(usage, "--metadata values must be strings")
		}
		out[key] = str
	}
	return out, nil
}

func (r *runner) cmdHealth(args []string) error {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	if err := parseFlags(fs, args, healthUsage); err != nil {
		return err
	}
	cl, err := r.newAPIClient(false)
	if err != nil {
		return err
	}
	res, err := cl.Health(r.ctx)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdReady(args []string) error {
	fs := flag.NewFlagSet("ready", flag.ContinueOnError)
	if err := parseFlags(fs, args, readyUsage); err != nil {
		return err
	}
	cl, err := r.newAPIClient(false)
	if err != nil {
		return err
	}
	res, err := cl.Ready(r.ctx)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdBootstrap(args []string) error {
	fs := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	organization := fs.String("organization", "", "organization name")
	owner := fs.String("owner", "", "owner display name")
	email := fs.String("email", "", "owner email")
	if err := parseFlags(fs, args, bootstrapUsage); err != nil {
		return err
	}
	if err := requireFlag(bootstrapUsage, "organization", *organization); err != nil {
		return err
	}
	if err := requireFlag(bootstrapUsage, "owner", *owner); err != nil {
		return err
	}
	if err := requireFlag(bootstrapUsage, "email", *email); err != nil {
		return err
	}
	cl, err := r.newBootstrapClient()
	if err != nil {
		return err
	}
	res, err := cl.Bootstrap(r.ctx, client.BootstrapRequest{
		OrganizationName: *organization,
		OwnerDisplayName: *owner,
		OwnerEmail:       *email,
	})
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMe(args []string) error {
	fs := flag.NewFlagSet("me", flag.ContinueOnError)
	if err := parseFlags(fs, args, meUsage); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.Me(r.ctx)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchWorkspaces(args []string) error {
	sub, rest, err := r.subcommand("workspaces", args, workspacesUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		return r.cmdWorkspacesCreate(rest)
	case "list":
		return r.cmdWorkspacesList(rest)
	default:
		return &usageError{msg: "unknown workspaces subcommand " + sub, usage: workspacesUsage}
	}
}

func (r *runner) cmdWorkspacesList(args []string) error {
	fs := flag.NewFlagSet("workspaces list", flag.ContinueOnError)
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, workspacesListUsage); err != nil {
		return err
	}
	params, err := parseListPage(workspacesListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/workspaces", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdWorkspacesCreate(args []string) error {
	fs := flag.NewFlagSet("workspaces create", flag.ContinueOnError)
	name := fs.String("name", "", "workspace name")
	if err := parseFlags(fs, args, workspacesCreateUsage); err != nil {
		return err
	}
	if err := requireFlag(workspacesCreateUsage, "name", *name); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.CreateWorkspace(r.ctx, *name)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchProjects(args []string) error {
	sub, rest, err := r.subcommand("projects", args, projectsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		return r.cmdProjectsCreate(rest)
	case "list":
		return r.cmdProjectsList(rest)
	case "current":
		return r.cmdProjectsCurrent(rest)
	default:
		return &usageError{msg: "unknown projects subcommand " + sub, usage: projectsUsage}
	}
}

func (r *runner) cmdProjectsCurrent(args []string) error {
	fs := flag.NewFlagSet("projects current", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "directory used to resolve the repository binding")
	idOnly := fs.Bool("id-only", false, "print only the resolved project ID")
	if err := parseFlags(fs, args, projectsCurrentUsage); err != nil {
		return err
	}
	projectID, source, err := r.resolveProjectIDWithSource("", strings.TrimSpace(*cwd))
	if err != nil {
		return err
	}
	if *idOnly {
		if projectID != "" {
			_, err := fmt.Fprintln(r.stdout, projectID)
			return err
		}
		return nil
	}
	return r.writeJSON(map[string]any{
		"project_id": projectID,
		"source":     source,
	})
}

func (r *runner) cmdProjectsCreate(args []string) error {
	fs := flag.NewFlagSet("projects create", flag.ContinueOnError)
	workspace := fs.String("workspace", "", "workspace ID")
	name := fs.String("name", "", "project name")
	description := fs.String("description", "", "project description")
	if err := parseFlags(fs, args, projectsCreateUsage); err != nil {
		return err
	}
	if err := requireFlag(projectsCreateUsage, "workspace", *workspace); err != nil {
		return err
	}
	if err := requireFlag(projectsCreateUsage, "name", *name); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.CreateProject(r.ctx, *workspace, *name, *description)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdProjectsList(args []string) error {
	fs := flag.NewFlagSet("projects list", flag.ContinueOnError)
	workspace := fs.String("workspace", "", "workspace ID filter")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, projectsListUsage); err != nil {
		return err
	}
	params, err := parseListPage(projectsListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*workspace) != "" {
		params.Set("workspace_id", *workspace)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/projects", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchPrincipals(args []string) error {
	sub, rest, err := r.subcommand("principals", args, principalsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		return r.cmdPrincipalsCreate(rest)
	case "list":
		return r.cmdPrincipalsList(rest)
	default:
		return &usageError{msg: "unknown principals subcommand " + sub, usage: principalsUsage}
	}
}

func (r *runner) cmdPrincipalsList(args []string) error {
	fs := flag.NewFlagSet("principals list", flag.ContinueOnError)
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, principalsListUsage); err != nil {
		return err
	}
	params, err := parseListPage(principalsListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/principals", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdPrincipalsCreate(args []string) error {
	fs := flag.NewFlagSet("principals create", flag.ContinueOnError)
	kind := fs.String("kind", "", "principal kind: human or agent")
	name := fs.String("name", "", "display name")
	email := fs.String("email", "", "email")
	role := fs.String("role", "", "role")
	provider := fs.String("provider", "", "agent provider")
	model := fs.String("model", "", "agent model")
	modelVersion := fs.String("model-version", "", "agent model version")
	reasoningMode := fs.String("reasoning-mode", "", "agent reasoning mode")
	reasoningEffort := fs.String("reasoning-effort", "", "agent reasoning effort")
	temperature := fs.Float64("temperature", 0, "agent temperature in [0, 2]")
	topP := fs.Float64("top-p", 0, "agent top_p in (0, 1]")
	harness := fs.String("harness", "", "agent harness name")
	harnessVersion := fs.String("harness-version", "", "agent harness version")
	clientVersion := fs.String("client-version", "", "agent client version")
	promptTemplateID := fs.String("prompt-template-id", "", "agent prompt template ID")
	sessionID := fs.String("session-id", "", "agent session ID")
	runID := fs.String("run-id", "", "agent run ID")
	executionMode := fs.String("execution-mode", "", "agent execution mode")
	metadataRaw := fs.String("metadata", "", "metadata JSON object of string values")
	if err := parseFlags(fs, args, principalsCreateUsage); err != nil {
		return err
	}
	if err := requireFlag(principalsCreateUsage, "kind", *kind); err != nil {
		return err
	}
	if err := requireFlag(principalsCreateUsage, "name", *name); err != nil {
		return err
	}
	agentFlags := []string{
		"provider", "model", "model-version", "reasoning-mode", "reasoning-effort",
		"temperature", "top-p", "harness", "harness-version", "client-version",
		"prompt-template-id", "session-id", "run-id", "execution-mode", "metadata",
	}
	switch *kind {
	case "human":
		for _, name := range agentFlags {
			if wasSet(fs, name) {
				return usagef(principalsCreateUsage, "--%s is only valid with --kind agent", name)
			}
		}
	case "agent":
		if err := requireFlag(principalsCreateUsage, "provider", *provider); err != nil {
			return err
		}
		if err := requireFlag(principalsCreateUsage, "model", *model); err != nil {
			return err
		}
	default:
		return usagef(principalsCreateUsage, "--kind must be human or agent")
	}
	body := map[string]any{
		"kind":         *kind,
		"display_name": *name,
	}
	if strings.TrimSpace(*email) != "" {
		body["email"] = *email
	}
	if strings.TrimSpace(*role) != "" {
		body["role"] = *role
	}
	if *kind == "agent" {
		params := agentmeta.AgentParameters{
			Provider:         *provider,
			Model:            *model,
			ModelVersion:     *modelVersion,
			ReasoningMode:    *reasoningMode,
			ReasoningEffort:  *reasoningEffort,
			Harness:          *harness,
			HarnessVersion:   *harnessVersion,
			ClientVersion:    *clientVersion,
			PromptTemplateID: *promptTemplateID,
			SessionID:        *sessionID,
			RunID:            *runID,
		}
		if strings.TrimSpace(*executionMode) != "" {
			params.ExecutionMode = agentmeta.ExecutionMode(*executionMode)
		}
		if wasSet(fs, "temperature") {
			value := *temperature
			params.Temperature = &value
		}
		if wasSet(fs, "top-p") {
			value := *topP
			params.TopP = &value
		}
		if wasSet(fs, "metadata") {
			metadata, err := parseMetadataFlag(principalsCreateUsage, *metadataRaw)
			if err != nil {
				return err
			}
			params.Metadata = metadata
		}
		if err := params.Validate(); err != nil {
			return usagef(principalsCreateUsage, "%v", err)
		}
		normalized := params.Normalize()
		payload := map[string]any{
			"provider": normalized.Provider,
			"model":    normalized.Model,
		}
		optionalStrings := map[string]string{
			"model_version":      normalized.ModelVersion,
			"reasoning_mode":     normalized.ReasoningMode,
			"reasoning_effort":   normalized.ReasoningEffort,
			"harness":            normalized.Harness,
			"harness_version":    normalized.HarnessVersion,
			"client_version":     normalized.ClientVersion,
			"prompt_template_id": normalized.PromptTemplateID,
			"session_id":         normalized.SessionID,
			"run_id":             normalized.RunID,
		}
		for key, value := range optionalStrings {
			if value != "" {
				payload[key] = value
			}
		}
		if strings.TrimSpace(*executionMode) != "" {
			payload["execution_mode"] = string(normalized.ExecutionMode)
		}
		if normalized.Temperature != nil {
			payload["temperature"] = *normalized.Temperature
		}
		if normalized.TopP != nil {
			payload["top_p"] = *normalized.TopP
		}
		if len(normalized.Metadata) > 0 {
			payload["metadata"] = normalized.Metadata
		}
		body["agent_parameters"] = payload
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.CreatePrincipal(r.ctx, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchTokens(args []string) error {
	sub, rest, err := r.subcommand("tokens", args, tokensUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "issue":
		return r.cmdTokensIssue(rest)
	case "update":
		return r.cmdTokensUpdate(rest)
	case "revoke":
		return r.cmdTokensRevoke(rest)
	case "list":
		return r.cmdTokensList(rest)
	default:
		return &usageError{msg: "unknown tokens subcommand " + sub, usage: tokensUsage}
	}
}

func (r *runner) cmdTokensIssue(args []string) error {
	fs := flag.NewFlagSet("tokens issue", flag.ContinueOnError)
	principal := fs.String("principal", "", "principal ID")
	label := fs.String("label", "", "token label")
	expiresRaw := fs.String("expires-at", "", "RFC3339 expiry")
	var scopeFlags stringList
	fs.Var(&scopeFlags, "scope", "scope TYPE:ID:ACCESS (repeatable)")
	if err := parseFlags(fs, args, tokensIssueUsage); err != nil {
		return err
	}
	if err := requireFlag(tokensIssueUsage, "principal", *principal); err != nil {
		return err
	}
	if err := requireFlag(tokensIssueUsage, "label", *label); err != nil {
		return err
	}
	var expiresAt *time.Time
	if wasSet(fs, "expires-at") {
		raw := strings.TrimSpace(*expiresRaw)
		if raw == "" {
			return usagef(tokensIssueUsage, "--expires-at must not be blank")
		}
		parsed, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return usagef(tokensIssueUsage, "--expires-at must be an RFC3339 timestamp")
		}
		expiresAt = &parsed
	}
	scopes, err := parseTokenScopeFlags(tokensIssueUsage, scopeFlags)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.IssueTokenWithScopes(r.ctx, *principal, *label, expiresAt, scopes)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTokensUpdate(args []string) error {
	fs := flag.NewFlagSet("tokens update", flag.ContinueOnError)
	tokenID := fs.String("token-id", "", "token ID")
	clearScopes := fs.Bool("clear", false, "remove all scopes (organization-wide)")
	var scopeFlags stringList
	fs.Var(&scopeFlags, "scope", "scope TYPE:ID:ACCESS (repeatable)")
	if err := parseFlags(fs, args, tokensUpdateUsage); err != nil {
		return err
	}
	if err := requireFlag(tokensUpdateUsage, "token-id", *tokenID); err != nil {
		return err
	}
	if *clearScopes && len(scopeFlags) > 0 {
		return usagef(tokensUpdateUsage, "--clear cannot be combined with --scope")
	}
	if !*clearScopes && len(scopeFlags) == 0 {
		return usagef(tokensUpdateUsage, "provide --scope or --clear")
	}
	scopes, err := parseTokenScopeFlags(tokensUpdateUsage, scopeFlags)
	if err != nil {
		return err
	}
	if *clearScopes {
		scopes = []events.TokenScope{}
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.UpdateTokenScopes(r.ctx, *tokenID, scopes)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func parseTokenScopeFlags(usage string, raw []string) ([]events.TokenScope, error) {
	scopes := make([]events.TokenScope, 0, len(raw))
	for _, item := range raw {
		parts := strings.Split(strings.TrimSpace(item), ":")
		if len(parts) != 3 {
			return nil, usagef(usage, "invalid --scope %q: expected TYPE:ID:ACCESS", item)
		}
		scopeType := strings.ToLower(strings.TrimSpace(parts[0]))
		scopeID := strings.TrimSpace(parts[1])
		access := strings.ToLower(strings.TrimSpace(parts[2]))
		if scopeType != "workspace" && scopeType != "project" {
			return nil, usagef(usage, "invalid --scope type %q: expected workspace or project", scopeType)
		}
		if scopeID == "" {
			return nil, usagef(usage, "invalid --scope %q: ID must not be blank", item)
		}
		if access != "read" && access != "write" {
			return nil, usagef(usage, "invalid --scope access %q: expected read or write", access)
		}
		scopes = append(scopes, events.TokenScope{Type: scopeType, ID: scopeID, Access: access})
	}
	return scopes, nil
}

func (r *runner) cmdTokensRevoke(args []string) error {
	fs := flag.NewFlagSet("tokens revoke", flag.ContinueOnError)
	tokenID := fs.String("token-id", "", "token ID")
	if err := parseFlags(fs, args, tokensRevokeUsage); err != nil {
		return err
	}
	if err := requireFlag(tokensRevokeUsage, "token-id", *tokenID); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	if err := cl.RevokeToken(r.ctx, *tokenID); err != nil {
		return err
	}
	return r.writeJSON(map[string]any{"revoked": true, "token_id": *tokenID})
}

func (r *runner) cmdTokensList(args []string) error {
	fs := flag.NewFlagSet("tokens list", flag.ContinueOnError)
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, tokensListUsage); err != nil {
		return err
	}
	params, err := parseListPage(tokensListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/tokens", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
