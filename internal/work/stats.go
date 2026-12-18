package work

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/ivangsm/corvo/internal/events"
)

// ProjectStats returns the fixed derived statistics projection for the
// project. It never reads or writes mutable aggregate counters; all values are
// computed from task, task_transition, handoff and time_entry rows using
// database-side aggregations and bounded projections. The returned maps are
// always non-nil.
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
	vars := map[string]any{"org_id": orgID, "project_id": projectID}

	var (
		taskRows       []map[string]any
		taskErr        error
		versionRows    []map[string]any
		versionErr     error
		transitionRows []map[string]any
		transitionErr  error
		timeRows       []map[string]any
		timeErr        error
		handoffRows    []map[string]any
		handoffErr     error
		wg             sync.WaitGroup
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		taskRows, taskErr = queryRows(ctx, s.s,
			`SELECT status, priority, count() AS total,
				math::sum(IF lease_id != NONE AND lease_expires_at != NONE AND lease_expires_at > time::now() THEN 1 ELSE 0 END) AS claimed,
				math::sum(IF lease_id != NONE AND (lease_expires_at = NONE OR lease_expires_at <= time::now()) THEN 1 ELSE 0 END) AS stuck
			FROM task WHERE org_id = $org_id AND project_id = $project_id
			GROUP BY status, priority;`, vars)
	}()
	go func() {
		defer wg.Done()
		versionRows, versionErr = queryRows(ctx, s.s,
			`SELECT workflow_id, version, definition_json FROM workflow_version
				WHERE org_id = $org_id AND project_id = $project_id;`, vars)
	}()
	go func() {
		defer wg.Done()
		transitionRows, transitionErr = queryRows(ctx, s.s,
			`SELECT to_status, count() AS total FROM task_transition
				WHERE org_id = $org_id AND project_id = $project_id
				GROUP BY to_status;`, vars)
	}()
	go func() {
		defer wg.Done()
		timeRows, timeErr = queryRows(ctx, s.s,
			`SELECT actor_kind, math::sum(duration_seconds) AS total FROM time_entry
				WHERE org_id = $org_id AND project_id = $project_id GROUP BY actor_kind;`, vars)
	}()
	go func() {
		defer wg.Done()
		handoffRows, handoffErr = queryRows(ctx, s.s,
			`SELECT count() AS total FROM handoff
				WHERE org_id = $org_id AND project_id = $project_id GROUP ALL;`, vars)
	}()
	wg.Wait()

	if taskErr != nil {
		return ProjectStats{}, fmt.Errorf("work: aggregate tasks for stats: %w", taskErr)
	}
	if versionErr != nil {
		return ProjectStats{}, fmt.Errorf("work: read workflow versions for stats: %w", versionErr)
	}
	if transitionErr != nil {
		return ProjectStats{}, fmt.Errorf("work: aggregate transitions for stats: %w", transitionErr)
	}
	if timeErr != nil {
		return ProjectStats{}, fmt.Errorf("work: aggregate time entries for stats: %w", timeErr)
	}
	if handoffErr != nil {
		return ProjectStats{}, fmt.Errorf("work: count handoffs for stats: %w", handoffErr)
	}

	for _, row := range taskRows {
		total, err := intValueOrError(row, "total")
		if err != nil {
			return ProjectStats{}, err
		}
		if total == 0 {
			continue
		}
		stats.TasksTotal += total
		status := stringValue(row["status"])
		stats.TasksByStatus[status] += total
		priority, ok := intValue(row["priority"])
		if !ok {
			return ProjectStats{}, fmt.Errorf("work: decode task priority for stats: unexpected %T", row["priority"])
		}
		stats.TasksByPriority[strconv.Itoa(priority)] += total
		claimed, err := intValueOrError(row, "claimed")
		if err != nil {
			return ProjectStats{}, err
		}
		stats.ClaimedTasks += claimed
		stuck, err := intValueOrError(row, "stuck")
		if err != nil {
			return ProjectStats{}, err
		}
		stats.StuckLeaseTasks += stuck
	}

	versionDefs := make(map[string]WorkflowDefinition, len(versionRows))
	potentialTerminal := make(map[string]bool)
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
		for _, state := range def.States {
			if isTerminalState(def, state.Name) {
				potentialTerminal[state.Name] = true
			}
		}
	}

	for _, row := range transitionRows {
		total, err := intValueOrError(row, "total")
		if err != nil {
			return ProjectStats{}, err
		}
		stats.TransitionsTotal += total
	}

	for _, row := range timeRows {
		duration, err := intValueOrError(row, "total")
		if err != nil {
			return ProjectStats{}, err
		}
		switch stringValue(row["actor_kind"]) {
		case "human":
			stats.TrackedSecondsHuman += duration
		case "agent":
			stats.TrackedSecondsAgent += duration
		}
	}

	if len(handoffRows) > 0 {
		total, err := intValueOrError(handoffRows[0], "total")
		if err != nil {
			return ProjectStats{}, err
		}
		stats.HandoffsTotal = total
	}

	if len(potentialTerminal) > 0 {
		terminalStatuses := make([]string, 0, len(potentialTerminal))
		for status := range potentialTerminal {
			terminalStatuses = append(terminalStatuses, status)
		}
		terminalTransitions, err := queryRows(ctx, s.s,
			`SELECT task_id, to_status, type::string(created_at) AS created_at
			FROM task_transition
			WHERE org_id = $org_id AND project_id = $project_id AND to_status IN $statuses
			ORDER BY created_at ASC, id ASC;`,
			map[string]any{"org_id": orgID, "project_id": projectID, "statuses": terminalStatuses})
		if err != nil {
			return ProjectStats{}, fmt.Errorf("work: read terminal transitions for stats: %w", err)
		}
		if len(terminalTransitions) > 0 {
			seenIDs := make(map[string]struct{})
			taskIDs := make([]string, 0)
			for _, row := range terminalTransitions {
				taskID := stringValue(row["task_id"])
				if _, ok := seenIDs[taskID]; ok {
					continue
				}
				seenIDs[taskID] = struct{}{}
				taskIDs = append(taskIDs, taskID)
			}
			taskRowsForCycle, err := queryRows(ctx, s.s,
				`SELECT record::id(id) AS id, workflow_id, workflow_version,
					type::string(created_at) AS created_at
				FROM task WHERE org_id = $org_id AND project_id = $project_id
					AND record::id(id) IN $ids;`,
				map[string]any{"org_id": orgID, "project_id": projectID, "ids": taskIDs})
			if err != nil {
				return ProjectStats{}, fmt.Errorf("work: read cycle task metadata for stats: %w", err)
			}
			type taskCycleInfo struct {
				def          WorkflowDefinition
				hasDef       bool
				createdAt    time.Time
				hasCreatedAt bool
			}
			taskInfo := make(map[string]taskCycleInfo, len(taskRowsForCycle))
			for _, row := range taskRowsForCycle {
				version, ok := intValue(row["workflow_version"])
				if !ok {
					return ProjectStats{}, fmt.Errorf("work: decode workflow_version for stats: unexpected %T", row["workflow_version"])
				}
				def, hasDef := versionDefs[stringValue(row["workflow_id"])+":"+strconv.Itoa(version)]
				info := taskCycleInfo{def: def, hasDef: hasDef}
				if createdRaw := stringValue(row["created_at"]); createdRaw != "" {
					if parsed, err := time.Parse(time.RFC3339Nano, createdRaw); err == nil {
						info.createdAt = parsed
						info.hasCreatedAt = true
					}
				}
				taskInfo[stringValue(row["id"])] = info
			}

			cycleSum := 0.0
			cycleCount := 0
			completed := make(map[string]bool)
			for _, row := range terminalTransitions {
				taskID := stringValue(row["task_id"])
				if completed[taskID] {
					continue
				}
				info, ok := taskInfo[taskID]
				if !ok || !info.hasCreatedAt || !info.hasDef {
					continue
				}
				if !isTerminalState(info.def, stringValue(row["to_status"])) {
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
		}
	}

	return stats, nil
}
