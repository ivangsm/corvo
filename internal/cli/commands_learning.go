package cli

import (
	"flag"
	"net/url"
	"strings"
)

const (
	capturesUsage = `Usage: corvo captures <record|list> [flags]

Subcommands:
  record --project ID --source S --kind K --summary SUM (--content TEXT | --content-file PATH|-) [--metadata JSON]
  list --project ID [--limit N] [--offset N]
`
	capturesRecordUsage = `Usage: corvo captures record --project ID --source S --kind K --summary SUM
       (--content TEXT | --content-file PATH|-) [--metadata JSON]
`
	capturesListUsage = `Usage: corvo captures list --project ID [--limit N] [--offset N]
`
	feedbackUsage = `Usage: corvo feedback <record> [flags]

Subcommands:
  record --project ID --target-type T --target-id ID --outcome accepted|rejected|corrected --note N
`
	feedbackRecordUsage = `Usage: corvo feedback record --project ID --target-type T --target-id ID
       --outcome accepted|rejected|corrected --note N
`
	mistakesUsage = `Usage: corvo mistakes <record|status> [flags]

Subcommands:
  record --project ID --root-cause R --correction C --recurrence-trigger T --verification V [--task ID] [--run ID] [--scope S]
  status --id ID --status S
`
	mistakesRecordUsage = `Usage: corvo mistakes record --project ID --root-cause R --correction C --recurrence-trigger T
       --verification V [--task ID] [--run ID] [--scope S]
`
	mistakesStatusUsage = `Usage: corvo mistakes status --id ID --status S
`
	lessonsUsage = `Usage: corvo lessons <propose|review|active|retire|proposed> [flags]

Subcommands:
  propose --project ID --title T --rule R --condition C --evidence E [--evidence E]... [--scope S] [--expires-at RFC3339]
  review --id ID --decision approve|reject --note N
  active [--workspace ID] [--project ID] [--limit N] [--offset N]
  retire --id ID --note N
  proposed [--project ID] [--limit N] [--offset N]
`
	lessonsProposeUsage = `Usage: corvo lessons propose --project ID --title T --rule R --condition C --evidence E [--evidence E]...
       [--scope S] [--expires-at RFC3339]
`
	lessonsReviewUsage = `Usage: corvo lessons review --id ID --decision approve|reject --note N
`
	lessonsActiveUsage = `Usage: corvo lessons active [--workspace ID] [--project ID] [--limit N] [--offset N]
`
	lessonsRetireUsage = `Usage: corvo lessons retire --id ID --note N
`
	lessonsProposedUsage = `Usage: corvo lessons proposed [--project ID] [--limit N] [--offset N]
`
)

func (r *runner) dispatchCaptures(args []string) error {
	sub, rest, err := r.subcommand("captures", args, capturesUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "record":
		return r.cmdCapturesRecord(rest)
	case "list":
		return r.cmdCapturesList(rest)
	default:
		return &usageError{msg: "unknown captures subcommand " + sub, usage: capturesUsage}
	}
}

func (r *runner) cmdCapturesRecord(args []string) error {
	fs := flag.NewFlagSet("captures record", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	source := fs.String("source", "", "capture source")
	kind := fs.String("kind", "", "capture kind")
	summary := fs.String("summary", "", "capture summary")
	content := fs.String("content", "", "capture content")
	contentFile := fs.String("content-file", "", "file path or - for stdin")
	metadataRaw := fs.String("metadata", "", "metadata JSON object")
	if err := parseFlags(fs, args, capturesRecordUsage); err != nil {
		return err
	}
	if err := requireFlag(capturesRecordUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(capturesRecordUsage, "source", *source); err != nil {
		return err
	}
	if err := requireFlag(capturesRecordUsage, "kind", *kind); err != nil {
		return err
	}
	if err := requireFlag(capturesRecordUsage, "summary", *summary); err != nil {
		return err
	}
	resolvedContent, err := r.resolveContent(fs, capturesRecordUsage, *content, *contentFile)
	if err != nil {
		return err
	}
	body := map[string]any{
		"source":  *source,
		"kind":    *kind,
		"summary": *summary,
		"content": resolvedContent,
	}
	if wasSet(fs, "metadata") {
		metadata, err := parseJSONObjectFlag(capturesRecordUsage, "metadata", *metadataRaw)
		if err != nil {
			return err
		}
		body["metadata"] = metadata
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RecordCapture(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdCapturesList(args []string) error {
	fs := flag.NewFlagSet("captures list", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, capturesListUsage); err != nil {
		return err
	}
	if err := requireFlag(capturesListUsage, "project", *project); err != nil {
		return err
	}
	params, err := parseListPage(capturesListUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/projects/"+url.PathEscape(*project)+"/captures", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchFeedback(args []string) error {
	sub, rest, err := r.subcommand("feedback", args, feedbackUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "record":
		return r.cmdFeedbackRecord(rest)
	default:
		return &usageError{msg: "unknown feedback subcommand " + sub, usage: feedbackUsage}
	}
}

func (r *runner) cmdFeedbackRecord(args []string) error {
	fs := flag.NewFlagSet("feedback record", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	targetType := fs.String("target-type", "", "target type")
	targetID := fs.String("target-id", "", "target ID")
	outcome := fs.String("outcome", "", "outcome: accepted, rejected, or corrected")
	note := fs.String("note", "", "feedback note")
	if err := parseFlags(fs, args, feedbackRecordUsage); err != nil {
		return err
	}
	if err := requireFlag(feedbackRecordUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(feedbackRecordUsage, "target-type", *targetType); err != nil {
		return err
	}
	if err := requireFlag(feedbackRecordUsage, "target-id", *targetID); err != nil {
		return err
	}
	if err := requireFlag(feedbackRecordUsage, "outcome", *outcome); err != nil {
		return err
	}
	switch *outcome {
	case "accepted", "rejected", "corrected":
	default:
		return usagef(feedbackRecordUsage, "--outcome must be accepted, rejected, or corrected")
	}
	if err := requireFlag(feedbackRecordUsage, "note", *note); err != nil {
		return err
	}
	body := map[string]any{
		"target_type": *targetType,
		"target_id":   *targetID,
		"outcome":     *outcome,
		"note":        *note,
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RecordFeedback(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchMistakes(args []string) error {
	sub, rest, err := r.subcommand("mistakes", args, mistakesUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "record":
		return r.cmdMistakesRecord(rest)
	case "status":
		return r.cmdMistakesStatus(rest)
	default:
		return &usageError{msg: "unknown mistakes subcommand " + sub, usage: mistakesUsage}
	}
}

func (r *runner) cmdMistakesRecord(args []string) error {
	fs := flag.NewFlagSet("mistakes record", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	rootCause := fs.String("root-cause", "", "root cause")
	correction := fs.String("correction", "", "correction")
	recurrenceTrigger := fs.String("recurrence-trigger", "", "recurrence trigger")
	verification := fs.String("verification", "", "verification")
	task := fs.String("task", "", "task ID")
	run := fs.String("run", "", "run ID")
	scope := fs.String("scope", "", "scope")
	if err := parseFlags(fs, args, mistakesRecordUsage); err != nil {
		return err
	}
	required := []struct {
		name  string
		value string
	}{
		{"project", *project},
		{"root-cause", *rootCause},
		{"correction", *correction},
		{"recurrence-trigger", *recurrenceTrigger},
		{"verification", *verification},
	}
	for _, flag := range required {
		if err := requireFlag(mistakesRecordUsage, flag.name, flag.value); err != nil {
			return err
		}
	}
	body := map[string]any{
		"root_cause":         *rootCause,
		"correction":         *correction,
		"recurrence_trigger": *recurrenceTrigger,
		"verification":       *verification,
	}
	if strings.TrimSpace(*task) != "" {
		body["task_id"] = *task
	}
	if strings.TrimSpace(*run) != "" {
		body["run_id"] = *run
	}
	if strings.TrimSpace(*scope) != "" {
		body["scope"] = *scope
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RecordMistake(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdMistakesStatus(args []string) error {
	fs := flag.NewFlagSet("mistakes status", flag.ContinueOnError)
	id := fs.String("id", "", "mistake ID")
	status := fs.String("status", "", "new status")
	if err := parseFlags(fs, args, mistakesStatusUsage); err != nil {
		return err
	}
	if err := requireFlag(mistakesStatusUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlag(mistakesStatusUsage, "status", *status); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.UpdateMistakeStatus(r.ctx, *id, *status)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) dispatchLessons(args []string) error {
	sub, rest, err := r.subcommand("lessons", args, lessonsUsage)
	if err != nil {
		return err
	}
	switch sub {
	case "propose":
		return r.cmdLessonsPropose(rest)
	case "review":
		return r.cmdLessonsReview(rest)
	case "active":
		return r.cmdLessonsActive(rest)
	case "retire":
		return r.cmdLessonsRetire(rest)
	case "proposed":
		return r.cmdLessonsProposed(rest)
	default:
		return &usageError{msg: "unknown lessons subcommand " + sub, usage: lessonsUsage}
	}
}

func (r *runner) cmdLessonsPropose(args []string) error {
	fs := flag.NewFlagSet("lessons propose", flag.ContinueOnError)
	project := fs.String("project", "", "project ID")
	title := fs.String("title", "", "lesson title")
	rule := fs.String("rule", "", "lesson rule")
	condition := fs.String("condition", "", "lesson condition")
	var evidence stringList
	fs.Var(&evidence, "evidence", "evidence reference (repeatable)")
	scope := fs.String("scope", "", "lesson scope")
	expiresAt := fs.String("expires-at", "", "RFC3339 expiry")
	if err := parseFlags(fs, args, lessonsProposeUsage); err != nil {
		return err
	}
	if err := requireFlag(lessonsProposeUsage, "project", *project); err != nil {
		return err
	}
	if err := requireFlag(lessonsProposeUsage, "title", *title); err != nil {
		return err
	}
	if err := requireFlag(lessonsProposeUsage, "rule", *rule); err != nil {
		return err
	}
	if err := requireFlag(lessonsProposeUsage, "condition", *condition); err != nil {
		return err
	}
	if len(evidence) == 0 {
		return usagef(lessonsProposeUsage, "missing required flag --evidence (repeatable)")
	}
	ev := make([]string, len(evidence))
	copy(ev, evidence)
	body := map[string]any{
		"title":     *title,
		"rule":      *rule,
		"condition": *condition,
		"evidence":  ev,
	}
	if strings.TrimSpace(*scope) != "" {
		body["scope"] = *scope
	}
	if wasSet(fs, "expires-at") {
		formatted, err := parseTimestamp(lessonsProposeUsage, "expires-at", *expiresAt)
		if err != nil {
			return err
		}
		body["expires_at"] = formatted
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ProposeLesson(r.ctx, *project, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdLessonsReview(args []string) error {
	fs := flag.NewFlagSet("lessons review", flag.ContinueOnError)
	id := fs.String("id", "", "lesson ID")
	decision := fs.String("decision", "", "decision: approve or reject")
	note := fs.String("note", "", "review note")
	if err := parseFlags(fs, args, lessonsReviewUsage); err != nil {
		return err
	}
	if err := requireFlag(lessonsReviewUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlag(lessonsReviewUsage, "decision", *decision); err != nil {
		return err
	}
	switch *decision {
	case "approve", "reject":
	default:
		return usagef(lessonsReviewUsage, "--decision must be approve or reject")
	}
	if err := requireFlag(lessonsReviewUsage, "note", *note); err != nil {
		return err
	}
	body := map[string]any{
		"decision": *decision,
		"note":     *note,
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.ReviewLesson(r.ctx, *id, body)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdLessonsActive(args []string) error {
	fs := flag.NewFlagSet("lessons active", flag.ContinueOnError)
	workspace := fs.String("workspace", "", "workspace ID")
	project := fs.String("project", "", "project ID")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, lessonsActiveUsage); err != nil {
		return err
	}
	params, err := parseListPage(lessonsActiveUsage, fs, *limit, *offset)
	if err != nil {
		return err
	}
	for key, value := range queryValues(
		"workspace_id", *workspace,
		"project_id", *project,
	) {
		params[key] = value
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.GetPage(r.ctx, "/v1/lessons/active", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdLessonsRetire(args []string) error {
	fs := flag.NewFlagSet("lessons retire", flag.ContinueOnError)
	id := fs.String("id", "", "lesson ID")
	note := fs.String("note", "", "retirement note")
	if err := parseFlags(fs, args, lessonsRetireUsage); err != nil {
		return err
	}
	if err := requireFlag(lessonsRetireUsage, "id", *id); err != nil {
		return err
	}
	if err := requireFlag(lessonsRetireUsage, "note", *note); err != nil {
		return err
	}
	cl, err := r.newAPIClient(true)
	if err != nil {
		return err
	}
	res, err := cl.RetireLesson(r.ctx, *id, *note)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}

func (r *runner) cmdLessonsProposed(args []string) error {
	fs := flag.NewFlagSet("lessons proposed", flag.ContinueOnError)
	project := fs.String("project", "", "project ID filter")
	limit := fs.Int("limit", 0, "page limit (1-200)")
	offset := fs.Int("offset", 0, "page offset")
	if err := parseFlags(fs, args, lessonsProposedUsage); err != nil {
		return err
	}
	params, err := parseListPage(lessonsProposedUsage, fs, *limit, *offset)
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
	res, err := cl.GetPage(r.ctx, "/v1/lessons/proposed", params)
	if err != nil {
		return err
	}
	return r.writeJSON(res)
}
