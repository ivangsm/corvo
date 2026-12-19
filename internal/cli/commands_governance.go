package cli

import (
	"flag"
	"strings"
)

const (
	instructionsUsage = `Usage: corvo instructions <create|update|effective|ack> [flags]

Subcommands:
  create --scope org|workspace|project [--workspace ID] [--project ID] --title T --body B [--priority P] [--expires-at RFC3339]
  update --id ID --expected-version N --title T --body B --priority P [--status active|archived] [--expires-at RFC3339]
  effective [--workspace ID] [--project ID]
  ack --id ID
`
	instructionsCreateUsage = `Usage: corvo instructions create --scope org|workspace|project [--workspace ID] [--project ID]
       --title T --body B [--priority P] [--expires-at RFC3339]
`
	instructionsUpdateUsage = `Usage: corvo instructions update --id ID --expected-version N --title T --body B --priority P
       [--status active|archived] [--expires-at RFC3339]
`
	instructionsEffectiveUsage = `Usage: corvo instructions effective [--workspace ID] [--project ID]
`
	instructionsAckUsage = `Usage: corvo instructions ack --id ID
`
	conflictsUsage = `Usage: corvo conflicts <open|resolve|list> [flags]

Subcommands:
  open --kind K --scope S [--workspace ID] [--project ID] --contenders JSON [flags]
  resolve --id ID --state STATE --reason TEXT
  list [--project ID]
`
	conflictsOpenUsage = `Usage: corvo conflicts open --kind K --scope S [--workspace ID] [--project ID] --contenders JSON
       [--requester-id ID] [--requester-kind K] [--automated] [--policy-floor TEXT] [--deadline RFC3339]
`
	conflictsResolveUsage = `Usage: corvo conflicts resolve --id ID --state STATE --reason TEXT
`
	conflictsListUsage = `Usage: corvo conflicts list [--project ID] [--limit N] [--offset N]
`
	confirmationsUsage = `Usage: corvo confirmations <request|decide|review|queue|pending> [flags]

Subcommands:
  request --action-type T --action-digest D --target-type T --target-id ID --target-version V
          --execution-mode MODE [--mode-source S] [--workspace ID] [--project ID] [--expires-at RFC3339]
  decide --id ID --approve[=true|false] --reason R
  review --id ID --notes N
  queue [--project ID] [--limit N] [--offset N]
  pending [--project ID] [--limit N] [--offset N]
`
	confirmationsRequestUsage = `Usage: corvo confirmations request --action-type T --action-digest D --target-type T --target-id ID
       --target-version V --execution-mode MODE [--mode-source S] [--workspace ID] [--project ID] [--expires-at RFC3339]
`
	confirmationsDecideUsage = `Usage: corvo confirmations decide --id ID --approve[=true|false] --reason R
`
	confirmationsReviewUsage = `Usage: corvo confirmations review --id ID --notes N
`
	confirmationsQueueUsage = `Usage: corvo confirmations queue [--project ID] [--limit N] [--offset N]
`
	confirmationsPendingUsage = `Usage: corvo confirmations pending [--project ID] [--limit N] [--offset N]
`
)

func (r *runner) dispatchInstructions(args []string) error {
	sub, rest, err := r.subcommand("instructions", args, instructionsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		return r.cmdInstructionsCreate(rest)
	case "update":
		return r.cmdInstructionsUpdate(rest)
	case "effective":
		return r.cmdInstructionsEffective(rest)
	case "ack":
		return r.cmdInstructionsAck(rest)
	default:
		return &usageError{msg: "unknown instructions subcommand " + sub, usage: instructionsUsage}
	}
}

func (r *runner) cmdInstructionsCreate(args []string) error {
	fs := flag.NewFlagSet("instructions create", flag.ContinueOnError)
	scope := fs.String("scope", "", "scope: org, workspace, or project")
	workspace := fs.String("workspace", "", "workspace ID")
	project := fs.String("project", "", "project ID")
	title := fs.String("title", "", "instruction title")
	bodyText := fs.String("body", "", "instruction body")
	priority := fs.String("priority", "", "instruction priority")
	expiresAt := fs.String("expires-at", "", "RFC3339 expiry")
	if err := parseFlags(fs, args, instructionsCreateUsage); err != nil {
		return err
	}
	if err := requireFlag(instructionsCreateUsage, "scope", *scope); err != nil {
		return err
	}
	switch *scope {
	case "org", "workspace", "project":
	default:
		return usagef(instructionsCreateUsage, "--scope must be org, workspace, or project")
	}
	if err := requireFlag(instructionsCreateUsage, "title", *title); err != nil {
		return err
	}
	if err := requireFlag(instructionsCreateUsage, "body", *bodyText); err != nil {
		return err
	}
	body := map[string]any{
		"scope": *scope,
		"title": *title,
		"body":  *bodyText,
	}
	if strings.TrimSpace(*workspace) != "" {
		body["workspace_id"] = *workspace
	}
	if strings.TrimSpace(*project) != "" {
		body["project_id"] = *project
	}
	if strings.TrimSpace(*priority) != "" {
		body["priority"] = *priority
	}
	if wasSet(fs, "expires-at") {
		formatted, err := parseTimestamp(instructionsCreateUsage, "expires-at", *expiresAt)
		if err != nil {
			return err
		}
		body["expires_at"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.CreateInstruction(r.ctx, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdInstructionsUpdate(args []string) error {
	fs := flag.NewFlagSet("instructions update", flag.ContinueOnError)
	id := fs.String("id", "", "instruction ID")
	expectedVersion := fs.Int("expected-version", 0, "expected version")
	title := fs.String("title", "", "instruction title")
	bodyText := fs.String("body", "", "instruction body")
	priority := fs.String("priority", "", "instruction priority")
	status := fs.String("status", "", "status: active or archived")
	expiresAt := fs.String("expires-at", "", "RFC3339 expiry")
	if err := parseFlags(fs, args, instructionsUpdateUsage); err != nil {
		return err
	}
	if err := requireFlag(instructionsUpdateUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlagSet(instructionsUpdateUsage, fs, "expected-version"); err != nil {
		return err
	}
	if *expectedVersion <= 0 {
		return usagef(instructionsUpdateUsage, "--expected-version must be positive")
	}
	if err := requireFlag(instructionsUpdateUsage, "title", *title); err != nil {
		return err
	}
	if err := requireFlag(instructionsUpdateUsage, "body", *bodyText); err != nil {
		return err
	}
	if err := requireFlag(instructionsUpdateUsage, "priority", *priority); err != nil {
		return err
	}
	body := map[string]any{
		"expected_version": *expectedVersion,
		"title":            *title,
		"body":             *bodyText,
		"priority":         *priority,
	}
	if strings.TrimSpace(*status) != "" {
		switch *status {
		case "active", "archived":
			body["status"] = *status
		default:
			return usagef(instructionsUpdateUsage, "--status must be active or archived")
		}
	}
	if wasSet(fs, "expires-at") {
		formatted, err := parseTimestamp(instructionsUpdateUsage, "expires-at", *expiresAt)
		if err != nil {
			return err
		}
		body["expires_at"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.UpdateInstruction(r.ctx, *id, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdInstructionsEffective(args []string) error {
	fs := flag.NewFlagSet("instructions effective", flag.ContinueOnError)
	workspace := fs.String("workspace", "", "workspace ID")
	project := fs.String("project", "", "project ID")
	if err := parseFlags(fs, args, instructionsEffectiveUsage); err != nil {
		return err
	}
	params := queryValues(
		"workspace_id", *workspace,
		"project_id", *project,
	)
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ListEffectiveInstructions(r.ctx, params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdInstructionsAck(args []string) error {
	fs := flag.NewFlagSet("instructions ack", flag.ContinueOnError)
	id := fs.String("id", "", "instruction ID")
	if err := parseFlags(fs, args, instructionsAckUsage); err != nil {
		return err
	}
	if err := requireFlag(instructionsAckUsage, "id", *id); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.AckInstruction(r.ctx, *id)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchConflicts(args []string) error {
	sub, rest, err := r.subcommand("conflicts", args, conflictsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "open":
		return r.cmdConflictsOpen(rest)
	case "resolve":
		return r.cmdConflictsResolve(rest)
	case "list":
		return r.cmdConflictsList(rest)
	default:
		return &usageError{msg: "unknown conflicts subcommand " + sub, usage: conflictsUsage}
	}
}

func (r *runner) cmdConflictsOpen(args []string) error {
	fs := flag.NewFlagSet("conflicts open", flag.ContinueOnError)
	kind := fs.String("kind", "", "conflict kind")
	scope := fs.String("scope", "", "conflict scope")
	workspace := fs.String("workspace", "", "workspace ID")
	project := fs.String("project", "", "project ID")
	contendersRaw := fs.String("contenders", "", "contenders JSON array")
	requesterID := fs.String("requester-id", "", "requester principal ID")
	requesterKind := fs.String("requester-kind", "", "requester kind")
	automated := fs.Bool("automated", false, "automated conflict")
	policyFloor := fs.String("policy-floor", "", "policy floor applied")
	deadline := fs.String("deadline", "", "RFC3339 deadline")
	if err := parseFlags(fs, args, conflictsOpenUsage); err != nil {
		return err
	}
	if err := requireFlag(conflictsOpenUsage, "kind", *kind); err != nil {
		return err
	}
	if err := requireFlag(conflictsOpenUsage, "scope", *scope); err != nil {
		return err
	}
	if err := requireFlag(conflictsOpenUsage, "contenders", *contendersRaw); err != nil {
		return err
	}
	contenders, err := parseJSONObjectListFlag(conflictsOpenUsage, "contenders", *contendersRaw)
	if err != nil {
		return err
	}
	body := map[string]any{
		"kind":       *kind,
		"scope":      *scope,
		"contenders": contenders,
	}
	if strings.TrimSpace(*workspace) != "" {
		body["workspace_id"] = *workspace
	}
	if strings.TrimSpace(*project) != "" {
		body["project_id"] = *project
	}
	if strings.TrimSpace(*requesterID) != "" {
		body["requester_principal_id"] = *requesterID
	}
	if strings.TrimSpace(*requesterKind) != "" {
		body["requester_kind"] = *requesterKind
	}
	if *automated {
		body["automated"] = true
	}
	if strings.TrimSpace(*policyFloor) != "" {
		body["policy_floor_applied"] = *policyFloor
	}
	if wasSet(fs, "deadline") {
		formatted, err := parseTimestamp(conflictsOpenUsage, "deadline", *deadline)
		if err != nil {
			return err
		}
		body["deadline"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.OpenConflict(r.ctx, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdConflictsResolve(args []string) error {
	fs := flag.NewFlagSet("conflicts resolve", flag.ContinueOnError)
	id := fs.String("id", "", "conflict ID")
	state := fs.String("state", "", "resolution state")
	reason := fs.String("reason", "", "resolution reason")
	if err := parseFlags(fs, args, conflictsResolveUsage); err != nil {
		return err
	}
	if err := requireFlag(conflictsResolveUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlag(conflictsResolveUsage, "state", *state); err != nil {
		return err
	}
	if err := requireFlag(conflictsResolveUsage, "reason", *reason); err != nil {
		return err
	}
	body := map[string]any{
		"state":  *state,
		"reason": *reason,
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ResolveConflict(r.ctx, *id, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdConflictsList(args []string) error {
	fs := flag.NewFlagSet("conflicts list", flag.ContinueOnError)
	project := fs.String("project", "", "project ID filter")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, conflictsListUsage); err != nil {
		return err
	}
	params, err := parseListPage(conflictsListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*project) != "" {
		params.Set("project_id", *project)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/conflicts", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchConfirmations(args []string) error {
	sub, rest, err := r.subcommand("confirmations", args, confirmationsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "request":
		return r.cmdConfirmationsRequest(rest)
	case "decide":
		return r.cmdConfirmationsDecide(rest)
	case "review":
		return r.cmdConfirmationsReview(rest)
	case "queue":
		return r.cmdConfirmationsQueue(rest)
	case "pending":
		return r.cmdConfirmationsPending(rest)
	default:
		return &usageError{msg: "unknown confirmations subcommand " + sub, usage: confirmationsUsage}
	}
}

func (r *runner) cmdConfirmationsRequest(args []string) error {
	fs := flag.NewFlagSet("confirmations request", flag.ContinueOnError)
	actionType := fs.String("action-type", "", "action type")
	actionDigest := fs.String("action-digest", "", "action digest")
	targetType := fs.String("target-type", "", "target type")
	targetID := fs.String("target-id", "", "target ID")
	targetVersion := fs.String("target-version", "", "target version")
	executionMode := fs.String("execution-mode", "", "execution mode")
	modeSource := fs.String("mode-source", "", "mode source")
	workspace := fs.String("workspace", "", "workspace ID")
	project := fs.String("project", "", "project ID")
	expiresAt := fs.String("expires-at", "", "RFC3339 expiry")
	if err := parseFlags(fs, args, confirmationsRequestUsage); err != nil {
		return err
	}
	required := []struct {
		name  string
		value string
	}{
		{"action-type", *actionType},
		{"action-digest", *actionDigest},
		{"target-type", *targetType},
		{"target-id", *targetID},
		{"target-version", *targetVersion},
		{"execution-mode", *executionMode},
	}
	for _, flag := range required {
		if err := requireFlag(confirmationsRequestUsage, flag.name, flag.value); err != nil {
			return err
		}
	}
	body := map[string]any{
		"action_type":    *actionType,
		"action_digest":  *actionDigest,
		"target_type":    *targetType,
		"target_id":      *targetID,
		"target_version": *targetVersion,
		"execution_mode": *executionMode,
	}
	if strings.TrimSpace(*modeSource) != "" {
		body["mode_source"] = *modeSource
	}
	if strings.TrimSpace(*workspace) != "" {
		body["workspace_id"] = *workspace
	}
	if strings.TrimSpace(*project) != "" {
		body["project_id"] = *project
	}
	if wasSet(fs, "expires-at") {
		formatted, err := parseTimestamp(confirmationsRequestUsage, "expires-at", *expiresAt)
		if err != nil {
			return err
		}
		body["expires_at"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RequestConfirmation(r.ctx, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdConfirmationsDecide(args []string) error {
	fs := flag.NewFlagSet("confirmations decide", flag.ContinueOnError)
	id := fs.String("id", "", "confirmation ID")
	approve := fs.Bool("approve", false, "approve (true) or deny (false)")
	reason := fs.String("reason", "", "decision reason")
	if err := parseFlags(fs, args, confirmationsDecideUsage); err != nil {
		return err
	}
	if err := requireFlag(confirmationsDecideUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlagSet(confirmationsDecideUsage, fs, "approve"); err != nil {
		return err
	}
	if err := requireFlag(confirmationsDecideUsage, "reason", *reason); err != nil {
		return err
	}
	body := map[string]any{
		"approve": *approve,
		"reason":  *reason,
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.DecideConfirmation(r.ctx, *id, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdConfirmationsReview(args []string) error {
	fs := flag.NewFlagSet("confirmations review", flag.ContinueOnError)
	id := fs.String("id", "", "confirmation ID")
	notes := fs.String("notes", "", "review notes")
	if err := parseFlags(fs, args, confirmationsReviewUsage); err != nil {
		return err
	}
	if err := requireFlag(confirmationsReviewUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlag(confirmationsReviewUsage, "notes", *notes); err != nil {
		return err
	}
	body := map[string]any{"notes": *notes}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ReviewConfirmation(r.ctx, *id, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdConfirmationsQueue(args []string) error {
	fs := flag.NewFlagSet("confirmations queue", flag.ContinueOnError)
	project := fs.String("project", "", "project ID filter")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, confirmationsQueueUsage); err != nil {
		return err
	}
	params, err := parseListPage(confirmationsQueueUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*project) != "" {
		params.Set("project_id", *project)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/confirmations/review-queue", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdConfirmationsPending(args []string) error {
	fs := flag.NewFlagSet("confirmations pending", flag.ContinueOnError)
	project := fs.String("project", "", "project ID filter")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, confirmationsPendingUsage); err != nil {
		return err
	}
	params, err := parseListPage(confirmationsPendingUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*project) != "" {
		params.Set("project_id", *project)
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/confirmations/pending", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
