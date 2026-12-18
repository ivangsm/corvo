package work

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/ivangsm/corvo/internal/events"
)

// ProjectStats returns the fixed derived statistics projection for the
// project. It never reads or writes mutable aggregate counters; all values are
// computed from task, task_transition, handoff and time_entry rows. The
// returned maps are always non-nil.
func (s *Service) ProjectStats(ctx context.Context, actor events.Actor, orgID, projectID string) (ProjectStats, error) {
	if err := requireActorOrg(actor, orgID); err != nil {
		return ProjectStats{}, err
	}
	if err := s.requireStore(); err != nil {
		return ProjectStats{}, err
	}
	if _, err := loadProject(ctx, s.s, orgID, projectID); err != nil {
		return ProjectStats{}, err
	}

	stats := ProjectStats{
		ProjectID:       projectID,
		TasksByStatus:   make(map[string]int),
		TasksByPriority: make(map[string]int),
	}

	taskRows, err := queryRows(ctx, s.s,
		`SELECT record::id(id) AS id, status, priority, workflow_id, workflow_version, lease_id,
			(lease_id != NONE AND lease_expires_at != NONE AND lease_expires_at > time::now()) AS lease_active,
			(lease_id != NONE AND (lease_expires_at = NONE OR lease_expires_at <= time::now())) AS lease_stuck,
			type::string(created_at) AS created_at
		FROM task WHERE org_id = $org_id AND project_id = $project_id;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return ProjectStats{}, fmt.Errorf("work: read tasks for stats: %w", err)
	}

	type taskCycleInfo struct {
		workflowID      string
		workflowVersion int
		createdAt       time.Time
		hasCreatedAt    bool
	}
	taskInfo := make(map[string]taskCycleInfo, len(taskRows))
	for _, row := range taskRows {
		stats.TasksTotal++
		status := stringValue(row["status"])
		stats.TasksByStatus[status]++
		priority, ok := intValue(row["priority"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode task priority for stats: unexpected %T", row["priority"])
		}
		stats.TasksByPriority[strconv.Itoa(priority)]++
		leaseActive, ok := boolValue(row["lease_active"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode lease_active for stats: unexpected %T", row["lease_active"])
		}
		if leaseActive {
			stats.ClaimedTasks++
		}
		leaseStuck, ok := boolValue(row["lease_stuck"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode lease_stuck for stats: unexpected %T", row["lease_stuck"])
		}
		if leaseStuck {
			stats.StuckLeaseTasks++
		}
		info := taskCycleInfo{
			workflowID: stringValue(row["workflow_id"]),
		}
		version, ok := intValue(row["workflow_version"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode workflow_version for stats: unexpected %T", row["workflow_version"])
		}
		info.workflowVersion = version
		if createdRaw := stringValue(row["created_at"]); createdRaw != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, createdRaw); err == nil {
				info.createdAt = parsed
				info.hasCreatedAt = true
			}
		}
		taskInfo[stringValue(row["id"])] = info
	}

	versionRows, err := queryRows(ctx, s.s,
		`SELECT workflow_id, version, definition_json FROM workflow_version
			WHERE org_id = $org_id AND project_id = $project_id;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return ProjectStats{}, fmt.Errorf("work: read workflow versions for stats: %w", err)
	}
	versionDefs := make(map[string]WorkflowDefinition, len(versionRows))
	for _, row := range versionRows {
		version, ok := intValue(row["version"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode workflow version for stats: unexpected %T", row["version"])
		}
		def, err := decodeDefinition(stringValue(row["definition_json"]))
		if err != nil {
			return ProjectStats{}, err
		}
		versionDefs[stringValue(row["workflow_id"])+":"+strconv.Itoa(version)] = def
	}

	transitionRows, err := queryRows(ctx, s.s,
		`SELECT task_id, to_status, type::string(created_at) AS created_at
			FROM task_transition WHERE org_id = $org_id AND project_id = $project_id
			ORDER BY created_at ASC, id ASC;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return ProjectStats{}, fmt.Errorf("work: read transitions for stats: %w", err)
	}
	stats.TransitionsTotal = len(transitionRows)

	cycleSum := 0.0
	cycleCount := 0
	completed := make(map[string]bool)
	for _, row := range transitionRows {
		taskID := stringValue(row["task_id"])
		if completed[taskID] {
			continue
		}
		info, ok := taskInfo[taskID]
		if !ok || !info.hasCreatedAt {
			continue
		}
		key := info.workflowID + ":" + strconv.Itoa(info.workflowVersion)
		def, ok := versionDefs[key]
		if !ok {
			continue
		}
		if !isTerminalState(def, stringValue(row["to_status"])) {
			continue
		}
		transitionedAt, err := time.Parse(time.RFC3339Nano, stringValue(row["created_at"]))
		if err != nil {
			return ProjectStats{}, fmt.Errorf("work: parse transition created_at for stats: %w", err)
		}
		cycleSeconds := transitionedAt.Sub(info.createdAt).Seconds()
		if cycleSeconds < 0 {
			cycleSeconds = 0
		}
		cycleSum += cycleSeconds
		cycleCount++
		completed[taskID] = true
	}
	if cycleCount > 0 {
		stats.AvgCycleSeconds = cycleSum / float64(cycleCount)
	}

	timeRows, err := queryRows(ctx, s.s,
		`SELECT actor_kind, duration_seconds FROM time_entry
			WHERE org_id = $org_id AND project_id = $project_id;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return ProjectStats{}, fmt.Errorf("work: read time entries for stats: %w", err)
	}
	for _, row := range timeRows {
		duration, ok := intValue(row["duration_seconds"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode time duration for stats: unexpected %T", row["duration_seconds"])
		}
		switch stringValue(row["actor_kind"]) {
		case "human":
			stats.TrackedSecondsHuman += duration
		case "agent":
			stats.TrackedSecondsAgent += duration
		}
	}

	handoffRows, err := queryRows(ctx, s.s,
		`SELECT count() AS total FROM handoff
			WHERE org_id = $org_id AND project_id = $project_id GROUP ALL;`,
		map[string]any{"org_id": orgID, "project_id": projectID})
	if err != nil {
		return ProjectStats{}, fmt.Errorf("work: count handoffs for stats: %w", err)
	}
	if len(handoffRows) > 0 {
		total, err := intValueOrError(handoffRows[0], "total")
		if err != nil {
			return ProjectStats{}, err
		}
		stats.HandoffsTotal = total
	}

	return stats, nil
}
