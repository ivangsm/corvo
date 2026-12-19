package cli

import (
	"flag"
	"net/url"
	"strings"
)

const (
	workflowUsage = `Usage: corvo workflow <set|get> [flags]

Subcommands:
  set --project ID --file PATH|-   (JSON object with name and definition)
  get --project ID
`
	workflowSetUsage = `Usage: corvo workflow set --project ID --file PATH|-   (JSON object with name and definition)
`
	workflowGetUsage = `Usage: corvo workflow get --project ID
`
	tasksUsage = `Usage: corvo tasks <create|list|get|claim|renew|transition|handoff> [flags]

Subcommands:
  create --project ID --title T [--description D] [--priority N] [--parent ID] [--assignee ID] [--due-at RFC3339]
  list --project ID [--status S] [--assignee ID] [--parent ID] [--limit N] [--offset N]
  get --project ID --task ID
  claim --project ID [--task ID] --lease-ttl-seconds N
  renew --project ID --task ID --lease ID --ttl-seconds N
  transition --project ID --task ID --to STATUS [--lease ID] [--rationale TEXT]
  handoff --project ID --task ID --lease ID --outcome X --summary S [--evidence E]... [--complete] [--to-status S]
`
	tasksCreateUsage = `Usage: corvo tasks create --project ID --title T [--description D] [--priority N]
       [--parent ID] [--assignee ID] [--due-at RFC3339]
`
	tasksListUsage = `Usage: corvo tasks list --project ID [--status S] [--assignee ID] [--parent ID] [--limit N] [--offset N]
`
	tasksGetUsage = `Usage: corvo tasks get --project ID --task ID
`
	tasksClaimUsage = `Usage: corvo tasks claim --project ID [--task ID] --lease-ttl-seconds N
`
	tasksRenewUsage = `Usage: corvo tasks renew --project ID --task ID --lease ID --ttl-seconds N
`
	tasksTransitionUsage = `Usage: corvo tasks transition --project ID --task ID --to STATUS [--lease ID] [--rationale TEXT]
`
	tasksHandoffUsage = `Usage: corvo tasks handoff --project ID --task ID --lease ID --outcome X --summary S
       [--evidence E]... [--complete] [--to-status S]
`
	timeUsage = `Usage: corvo time <add|start|stop> [flags]

Subcommands:
  add --project ID --duration-seconds N [--task ID] [--notes N] [--started-at RFC3339]
  start --project ID [--task ID] [--notes N]
  stop --project ID --entry ID
`
	timeAddUsage = `Usage: corvo time add --project ID --duration-seconds N [--task ID] [--notes N] [--started-at RFC3339]
`
	timeStartUsage = `Usage: corvo time start --project ID [--task ID] [--notes N]
`
	timeStopUsage = `Usage: corvo time stop --project ID --entry ID
`
	statsUsage = `Usage: corvo stats --project ID
`
)

func (r *runner) dispatchWorkflow(args []string) error {
	sub, rest, err := r.subcommand("workflow", args, workflowUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "set":
		return r.cmdWorkflowSet(rest)
	case "get":
		return r.cmdWorkflowGet(rest)
	default:
		return &usageError{msg: "unknown workflow subcommand " + sub, usage: workflowUsage}
	}
}

func (r *runner) cmdWorkflowSet(args []string) error {
	fs := flag.NewFlagSet("workflow set", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	file := fs.String("file", "", "JSON file path or - for stdin")
	if err := parseFlags(fs, args, workflowSetUsage); err != nil {
		return err
	}
	if err := requireFlag(workflowSetUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(workflowSetUsage, "file", *file); err != nil {
		return err
	}
	raw, err := r.readPathOrStdin(*file)
	if err != nil {
		return err
	}
	body, err := parseJSONObjectBytes(workflowSetUsage, "workflow", raw)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.UpsertWorkflow(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdWorkflowGet(args []string) error {
	fs := flag.NewFlagSet("workflow get", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	if err := parseFlags(fs, args, workflowGetUsage); err != nil {
		return err
	}
	if err := requireFlag(workflowGetUsage, "project", *project); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetWorkflow(r.ctx, *project)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchTasks(args []string) error {
	sub, rest, err := r.subcommand("tasks", args, tasksUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		return r.cmdTasksCreate(rest)
	case "list":
		return r.cmdTasksList(rest)
	case "get":
		return r.cmdTasksGet(rest)
	case "claim":
		return r.cmdTasksClaim(rest)
	case "renew":
		return r.cmdTasksRenew(rest)
	case "transition":
		return r.cmdTasksTransition(rest)
	case "handoff":
		return r.cmdTasksHandoff(rest)
	default:
		return &usageError{msg: "unknown tasks subcommand " + sub, usage: tasksUsage}
	}
}

func (r *runner) cmdTasksCreate(args []string) error {
	fs := flag.NewFlagSet("tasks create", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	title := fs.String("title", "", "task title")
	description := fs.String("description", "", "task description")
	priority := fs.Int("priority", 0, "task priority")
	parent := fs.String("parent", "", "parent task ID")
	assignee := fs.String("assignee", "", "assignee principal ID")
	dueAt := fs.String("due-at", "", "RFC3339 due timestamp")
	if err := parseFlags(fs, args, tasksCreateUsage); err != nil {
		return err
	}
	if err := requireFlag(tasksCreateUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(tasksCreateUsage, "title", *title); err != nil {
		return err
	}
	body := map[string]any{"title": *title}
	if strings.TrimSpace(*description) != "" {
		body["description"] = *description
	}
	if wasSet(fs, "priority") {
		body["priority"] = *priority
	}
	if strings.TrimSpace(*parent) != "" {
		body["parent_task_id"] = *parent
	}
	if strings.TrimSpace(*assignee) != "" {
		body["assignee_principal_id"] = *assignee
	}
	if wasSet(fs, "due-at") {
		formatted, err := parseTimestamp(tasksCreateUsage, "due-at", *dueAt)
		if err != nil {
			return err
		}
		body["due_at"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.CreateTask(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTasksList(args []string) error {
	fs := flag.NewFlagSet("tasks list", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	status := fs.String("status", "", "status filter")
	assignee := fs.String("assignee", "", "assignee principal ID filter")
	parent := fs.String("parent", "", "parent task ID filter")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, tasksListUsage); err != nil {
		return err
	}
	if err := requireFlag(tasksListUsage, "project", *project); err != nil {
		return err
	}
	params, err := parseListPage(tasksListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	for key, value := range queryValues(
		"status", *status,
		"assignee_principal_id", *assignee,
		"parent_task_id", *parent,
	) {
		params[key] = value
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/projects/"+url.PathEscape(*project)+"/tasks", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTasksGet(args []string) error {
	fs := flag.NewFlagSet("tasks get", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	task := fs.String("task", "", "task ID")
	if err := parseFlags(fs, args, tasksGetUsage); err != nil {
		return err
	}
	if err := requireFlag(tasksGetUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(tasksGetUsage, "task", *task); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetTask(r.ctx, *project, *task)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTasksClaim(args []string) error {
	fs := flag.NewFlagSet("tasks claim", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	task := fs.String("task", "", "specific task ID")
	ttl := fs.Int("lease-ttl-seconds", 0, "lease TTL in seconds")
	if err := parseFlags(fs, args, tasksClaimUsage); err != nil {
		return err
	}
	if err := requireFlag(tasksClaimUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlagSet(tasksClaimUsage, fs, "lease-ttl-seconds"); err != nil {
		return err
	}
	if *ttl <= 0 {
		return usagef(tasksClaimUsage, "--lease-ttl-seconds must be positive")
	}
	body := map[string]any{"lease_ttl_seconds": *ttl}
	if strings.TrimSpace(*task) != "" {
		body["task_id"] = *task
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ClaimTask(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTasksRenew(args []string) error {
	fs := flag.NewFlagSet("tasks renew", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	task := fs.String("task", "", "task ID")
	lease := fs.String("lease", "", "lease ID")
	ttl := fs.Int("ttl-seconds", 0, "lease TTL in seconds")
	if err := parseFlags(fs, args, tasksRenewUsage); err != nil {
		return err
	}
	if err := requireFlag(tasksRenewUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(tasksRenewUsage, "task", *task); err != nil {
		return err
	}
	if err := requireFlag(tasksRenewUsage, "lease", *lease); err != nil {
		return err
	}
	if err := requireFlagSet(tasksRenewUsage, fs, "ttl-seconds"); err != nil {
		return err
	}
	if *ttl <= 0 {
		return usagef(tasksRenewUsage, "--ttl-seconds must be positive")
	}
	body := map[string]any{
		"lease_id":    *lease,
		"ttl_seconds": *ttl,
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RenewLease(r.ctx, *project, *task, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTasksTransition(args []string) error {
	fs := flag.NewFlagSet("tasks transition", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	task := fs.String("task", "", "task ID")
	to := fs.String("to", "", "target status")
	lease := fs.String("lease", "", "lease ID")
	rationale := fs.String("rationale", "", "transition rationale")
	if err := parseFlags(fs, args, tasksTransitionUsage); err != nil {
		return err
	}
	if err := requireFlag(tasksTransitionUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(tasksTransitionUsage, "task", *task); err != nil {
		return err
	}
	if err := requireFlag(tasksTransitionUsage, "to", *to); err != nil {
		return err
	}
	body := map[string]any{"to_status": *to}
	if strings.TrimSpace(*lease) != "" {
		body["lease_id"] = *lease
	}
	if strings.TrimSpace(*rationale) != "" {
		body["rationale"] = *rationale
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.TransitionTask(r.ctx, *project, *task, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTasksHandoff(args []string) error {
	fs := flag.NewFlagSet("tasks handoff", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	task := fs.String("task", "", "task ID")
	lease := fs.String("lease", "", "lease ID")
	outcome := fs.String("outcome", "", "handoff outcome")
	summary := fs.String("summary", "", "handoff summary")
	var evidence stringList
	fs.Var(&evidence, "evidence", "evidence item (repeatable)")
	complete := fs.Bool("complete", false, "complete the task with a transition")
	toStatus := fs.String("to-status", "", "status to transition to when completing")
	if err := parseFlags(fs, args, tasksHandoffUsage); err != nil {
		return err
	}
	required := []struct {
		name  string
		value string
	}{
		{"project", *project},
		{"task", *task},
		{"lease", *lease},
		{"outcome", *outcome},
		{"summary", *summary},
	}
	for _, flag := range required {
		if err := requireFlag(tasksHandoffUsage, flag.name, flag.value); err != nil {
			return err
		}
	}
	ev := make([]string, len(evidence))
	copy(ev, evidence)
	body := map[string]any{
		"lease_id": *lease,
		"outcome":  *outcome,
		"summary":  *summary,
		"evidence": ev,
	}
	if *complete {
		body["complete"] = true
	}
	if strings.TrimSpace(*toStatus) != "" {
		body["to_status"] = *toStatus
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RecordHandoff(r.ctx, *project, *task, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchTime(args []string) error {
	sub, rest, err := r.subcommand("time", args, timeUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "add":
		return r.cmdTimeAdd(rest)
	case "start":
		return r.cmdTimeStart(rest)
	case "stop":
		return r.cmdTimeStop(rest)
	default:
		return &usageError{msg: "unknown time subcommand " + sub, usage: timeUsage}
	}
}

func (r *runner) cmdTimeAdd(args []string) error {
	fs := flag.NewFlagSet("time add", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	duration := fs.Int("duration-seconds", 0, "duration in seconds")
	task := fs.String("task", "", "task ID")
	notes := fs.String("notes", "", "notes")
	startedAt := fs.String("started-at", "", "RFC3339 start timestamp")
	if err := parseFlags(fs, args, timeAddUsage); err != nil {
		return err
	}
	if err := requireFlag(timeAddUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlagSet(timeAddUsage, fs, "duration-seconds"); err != nil {
		return err
	}
	if *duration <= 0 {
		return usagef(timeAddUsage, "--duration-seconds must be positive")
	}
	body := map[string]any{"duration_seconds": *duration}
	if strings.TrimSpace(*task) != "" {
		body["task_id"] = *task
	}
	if strings.TrimSpace(*notes) != "" {
		body["notes"] = *notes
	}
	if wasSet(fs, "started-at") {
		formatted, err := parseTimestamp(timeAddUsage, "started-at", *startedAt)
		if err != nil {
			return err
		}
		body["started_at"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.AddTimeEntry(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTimeStart(args []string) error {
	fs := flag.NewFlagSet("time start", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	task := fs.String("task", "", "task ID")
	notes := fs.String("notes", "", "notes")
	if err := parseFlags(fs, args, timeStartUsage); err != nil {
		return err
	}
	if err := requireFlag(timeStartUsage, "project", *project); err != nil {
		return err
	}
	body := map[string]any{}
	if strings.TrimSpace(*task) != "" {
		body["task_id"] = *task
	}
	if strings.TrimSpace(*notes) != "" {
		body["notes"] = *notes
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.StartTimer(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdTimeStop(args []string) error {
	fs := flag.NewFlagSet("time stop", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	entry := fs.String("entry", "", "time entry ID")
	if err := parseFlags(fs, args, timeStopUsage); err != nil {
		return err
	}
	if err := requireFlag(timeStopUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(timeStopUsage, "entry", *entry); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.StopTimer(r.ctx, *project, *entry)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdStats(args []string) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	if err := parseFlags(fs, args, statsUsage); err != nil {
		return err
	}
	if err := requireFlag(statsUsage, "project", *project); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ProjectStats(r.ctx, *project)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
