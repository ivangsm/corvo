package cli

import (
	"flag"
	"strings"
	"time"

	"github.com/ivangsm/corvo/internal/client"
)

const (
	healthUsage = `Usage: corvo health

Checks API liveness (GET /healthz). Requires no token.
`
	readyUsage = `Usage: corvo ready

Checks API readiness (GET /readyz). Requires no token.
`
	bootstrapUsage = `Usage: corvo bootstrap --organization NAME --owner NAME --email EMAIL

Provisions an organization and owner (can create additional organizations when CORVO_BOOTSTRAP_TOKEN is set).
`
	meUsage = `Usage: corvo me

Returns the authenticated principal (GET /v1/me).
`
	workspacesUsage = `Usage: corvo workspaces <create> [flags]

Subcommands:
  create --name NAME
`
	workspacesCreateUsage = `Usage: corvo workspaces create --name NAME
`
	projectsUsage = `Usage: corvo projects <create|list> [flags]

Subcommands:
  create --workspace ID --name NAME [--description TEXT]
  list [--workspace ID]
`
	projectsCreateUsage = `Usage: corvo projects create --workspace ID --name NAME [--description TEXT]
`
	projectsListUsage = `Usage: corvo projects list [--workspace ID]
`
	principalsUsage = `Usage: corvo principals <create> [flags]

Subcommands:
  create --kind human|agent --name NAME [flags]
`
	principalsCreateUsage = `Usage: corvo principals create --kind human|agent --name NAME [--email EMAIL] [--role ROLE]
       [--provider P] [--model M] [--execution-mode MODE]
       [--reasoning-effort E] [--temperature F]

Agent-only flags: --provider (required for agent), --model (required for agent),
--execution-mode, --reasoning-effort, --temperature.
`
	tokensUsage = `Usage: corvo tokens <issue|revoke> [flags]

Subcommands:
  issue --principal ID --label LABEL [--expires-at RFC3339]
  revoke --token-id ID
`
	tokensIssueUsage = `Usage: corvo tokens issue --principal ID --label LABEL [--expires-at RFC3339]
`
	tokensRevokeUsage = `Usage: corvo tokens revoke --token-id ID
`
)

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
	default:
		return &usageError{msg: "unknown workspaces subcommand " + sub, usage: workspacesUsage}
	}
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
	default:
		return &usageError{msg: "unknown projects subcommand " + sub, usage: projectsUsage}
	}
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
	if err := parseFlags(fs, args, projectsListUsage); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ListProjects(r.ctx, *workspace)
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
	default:
		return &usageError{msg: "unknown principals subcommand " + sub, usage: principalsUsage}
	}
}

func (r *runner) cmdPrincipalsCreate(args []string) error {
	fs := flag.NewFlagSet("principals create", flag.ContinueOnError)
	kind := fs.String("kind", "", "principal kind: human or agent")
	name := fs.String("name", "", "display name")
	email := fs.String("email", "", "email")
	role := fs.String("role", "", "role")
	provider := fs.String("provider", "", "agent provider")
	model := fs.String("model", "", "agent model")
	executionMode := fs.String("execution-mode", "", "agent execution mode")
	reasoningEffort := fs.String("reasoning-effort", "", "agent reasoning effort")
	temperature := fs.Float64("temperature", 0, "agent temperature")
	if err := parseFlags(fs, args, principalsCreateUsage); err != nil {
		return err
	}
	if err := requireFlag(principalsCreateUsage, "kind", *kind); err != nil {
		return err
	}
	if err := requireFlag(principalsCreateUsage, "name", *name); err != nil {
		return err
	}
	agentFlags := []string{"provider", "model", "execution-mode", "reasoning-effort", "temperature"}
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
		params := map[string]any{
			"provider": *provider,
			"model":    *model,
		}
		if strings.TrimSpace(*executionMode) != "" {
			params["execution_mode"] = *executionMode
		}
		if strings.TrimSpace(*reasoningEffort) != "" {
			params["reasoning_effort"] = *reasoningEffort
		}
		if wasSet(fs, "temperature") {
			params["temperature"] = *temperature
		}
		body["agent_parameters"] = params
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
	case "revoke":
		return r.cmdTokensRevoke(rest)
	default:
		return &usageError{msg: "unknown tokens subcommand " + sub, usage: tokensUsage}
	}
}

func (r *runner) cmdTokensIssue(args []string) error {
	fs := flag.NewFlagSet("tokens issue", flag.ContinueOnError)
	principal := fs.String("principal", "", "principal ID")
	label := fs.String("label", "", "token label")
	expiresRaw := fs.String("expires-at", "", "RFC3339 expiry")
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
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.IssueToken(r.ctx, *principal, *label, expiresAt)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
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
