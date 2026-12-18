package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ivangsm/corvo/internal/work"
)

func TestWorkAPIFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	fx := env.newProjectFixture("Work Alpha")
	base := "/v1/projects/" + fx.Project.ID

	if rec := env.do(http.MethodGet, base+"/workflow", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated workflow status = %d, want 401", rec.Code)
	}

	var workflow work.Workflow
	t.Run("workflow upsert and validation", func(t *testing.T) {
		badRec := env.doWithToken(http.MethodPut, base+"/workflow", fx.Token, map[string]any{
			"name": "Bad",
			"definition": map[string]any{
				"initial_state": "todo",
				"states":        []any{},
				"transitions":   []any{},
			},
		})
		assertError(t, badRec, http.StatusBadRequest, "invalid_argument", "")

		rec := env.doWithToken(http.MethodPut, base+"/workflow", fx.Token, map[string]any{
			"name": "Delivery",
			"definition": map[string]any{
				"initial_state": "todo",
				"states": []map[string]any{
					{"name": "todo"},
					{"name": "in_progress", "wip_limit": 1},
					{"name": "review"},
					{"name": "done"},
				},
				"transitions": []map[string]any{
					{"from": "todo", "to": "in_progress"},
					{"from": "in_progress", "to": "review"},
					{"from": "in_progress", "to": "done"},
					{"from": "review", "to": "done"},
				},
			},
		})
		workflow = decodeBodyAt[work.Workflow](t, rec, http.StatusOK)
		if workflow.Version != 1 || workflow.ProjectID != fx.Project.ID ||
			workflow.WorkspaceID != fx.Workspace.ID || workflow.Definition.InitialState != "todo" ||
			len(workflow.Definition.States) != 4 {
			t.Fatalf("workflow = %+v", workflow)
		}
		getRec := env.doWithToken(http.MethodGet, base+"/workflow", fx.Token, nil)
		got := decodeBodyAt[work.Workflow](t, getRec, http.StatusOK)
		if got.ID != workflow.ID || got.Version != 1 {
			t.Fatalf("GetWorkflow = %+v", got)
		}
	})

	var task1, task2, task3 work.Task
	t.Run("tasks create list get and filters", func(t *testing.T) {
		invalidDue := env.doWithToken(http.MethodPost, base+"/tasks", fx.Token, map[string]any{
			"title":  "Bad due",
			"due_at": "not-a-time",
		})
		assertError(t, invalidDue, http.StatusBadRequest, "invalid_argument", "")

		rec := env.doWithToken(http.MethodPost, base+"/tasks", fx.Token, map[string]any{
			"title":                 "Task One",
			"description":           "Primary task",
			"priority":              2,
			"assignee_principal_id": fx.Owner.ID,
			"due_at":                "2027-01-01T00:00:00Z",
		})
		task1 = decodeBodyAt[work.Task](t, rec, http.StatusCreated)
		if task1.Status != "todo" || task1.Priority != 2 || task1.WorkflowID != workflow.ID ||
			task1.WorkflowVersion != 1 || task1.AssigneePrincipalID == nil ||
			*task1.AssigneePrincipalID != fx.Owner.ID || task1.DueAt == nil ||
			task1.CreatedBy != fx.Owner.ID {
			t.Fatalf("task1 = %+v", task1)
		}

		task2 = decodeBodyAt[work.Task](t, env.doWithToken(http.MethodPost, base+"/tasks", fx.Token, map[string]any{
			"title":    "Task Two",
			"priority": 1,
		}), http.StatusCreated)
		task3 = decodeBodyAt[work.Task](t, env.doWithToken(http.MethodPost, base+"/tasks", fx.Token, map[string]any{
			"title":          "Subtask",
			"parent_task_id": task1.ID,
		}), http.StatusCreated)

		got := decodeBodyAt[work.Task](t, env.doWithToken(http.MethodGet, base+"/tasks/"+task1.ID, fx.Token, nil), http.StatusOK)
		if got.ID != task1.ID || got.Title != "Task One" {
			t.Fatalf("GetTask = %+v", got)
		}

		list := decodeBodyAt[struct {
			Tasks []work.Task `json:"tasks"`
		}](t, env.doWithToken(http.MethodGet, base+"/tasks", fx.Token, nil), http.StatusOK)
		if len(list.Tasks) != 3 {
			t.Fatalf("tasks list len = %d, want 3: %+v", len(list.Tasks), list.Tasks)
		}

		byAssignee := decodeBodyAt[struct {
			Tasks []work.Task `json:"tasks"`
		}](t, env.doWithToken(http.MethodGet, base+"/tasks?assignee_principal_id="+fx.Owner.ID, fx.Token, nil), http.StatusOK)
		if len(byAssignee.Tasks) != 1 || byAssignee.Tasks[0].ID != task1.ID {
			t.Fatalf("assignee filter = %+v", byAssignee.Tasks)
		}
		byParent := decodeBodyAt[struct {
			Tasks []work.Task `json:"tasks"`
		}](t, env.doWithToken(http.MethodGet, base+"/tasks?parent_task_id="+task1.ID, fx.Token, nil), http.StatusOK)
		if len(byParent.Tasks) != 1 || byParent.Tasks[0].ID != task3.ID {
			t.Fatalf("parent filter = %+v", byParent.Tasks)
		}
		emptyRec := env.doWithToken(http.MethodGet, base+"/tasks?status=done", fx.Token, nil)
		empty := decodeBodyAt[struct {
			Tasks []work.Task `json:"tasks"`
		}](t, emptyRec, http.StatusOK)
		if empty.Tasks == nil || len(empty.Tasks) != 0 || !strings.Contains(emptyRec.Body.String(), `"tasks":[]`) {
			t.Fatalf("empty status filter = %#v body=%s", empty.Tasks, emptyRec.Body.String())
		}
	})

	t.Run("claim renew fencing transition and WIP", func(t *testing.T) {
		badTTL := env.doWithToken(http.MethodPost, base+"/tasks/claim", fx.Token, map[string]any{
			"task_id":           task1.ID,
			"lease_ttl_seconds": 0,
		})
		assertError(t, badTTL, http.StatusBadRequest, "invalid_argument", "")

		claimed := decodeBodyAt[work.Task](t, env.doWithToken(http.MethodPost, base+"/tasks/claim", fx.Token, map[string]any{
			"task_id":           task1.ID,
			"lease_ttl_seconds": 60,
		}), http.StatusOK)
		if claimed.LeaseID == nil || claimed.LeaseOwner == nil || *claimed.LeaseOwner != fx.Owner.ID ||
			claimed.Attempts != 1 || claimed.LeaseExpiresAt == nil {
			t.Fatalf("claimed task = %+v", claimed)
		}
		leaseID := *claimed.LeaseID

		dupClaim := env.doWithToken(http.MethodPost, base+"/tasks/claim", fx.Token, map[string]any{
			"task_id":           task1.ID,
			"lease_ttl_seconds": 60,
		})
		assertError(t, dupClaim, http.StatusConflict, "conflict", "")

		wrongRenew := env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/lease/renew", fx.Token, map[string]any{
			"lease_id":    "lse_wrong",
			"ttl_seconds": 120,
		})
		assertError(t, wrongRenew, http.StatusConflict, "conflict", "")
		hugeRenew := env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/lease/renew", fx.Token, map[string]any{
			"lease_id":    leaseID,
			"ttl_seconds": 24*60*60 + 1,
		})
		assertError(t, hugeRenew, http.StatusBadRequest, "invalid_argument", "")

		renewed := decodeBodyAt[work.Task](t, env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/lease/renew", fx.Token, map[string]any{
			"lease_id":    leaseID,
			"ttl_seconds": 120,
		}), http.StatusOK)
		if renewed.LeaseID == nil || *renewed.LeaseID != leaseID || renewed.LeaseExpiresAt == nil {
			t.Fatalf("renewed task = %+v", renewed)
		}

		wrongLease := env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/transition", fx.Token, map[string]any{
			"to_status": "in_progress",
			"lease_id":  "lse_wrong",
		})
		assertError(t, wrongLease, http.StatusConflict, "conflict", "")

		moved := decodeBodyAt[work.Task](t, env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/transition", fx.Token, map[string]any{
			"to_status": "in_progress",
			"lease_id":  leaseID,
			"rationale": "starting work",
		}), http.StatusOK)
		if moved.Status != "in_progress" || moved.LeaseID == nil || *moved.LeaseID != leaseID {
			t.Fatalf("transitioned task = %+v", moved)
		}

		wipRec := env.doWithToken(http.MethodPost, base+"/tasks/"+task2.ID+"/transition", fx.Token, map[string]any{
			"to_status": "in_progress",
		})
		assertError(t, wipRec, http.StatusConflict, "conflict", "")

		notAllowed := env.doWithToken(http.MethodPost, base+"/tasks/"+task2.ID+"/transition", fx.Token, map[string]any{
			"to_status": "done",
		})
		assertError(t, notAllowed, http.StatusConflict, "conflict", "")
	})

	t.Run("handoff complete and validation", func(t *testing.T) {
		task := decodeBodyAt[work.Task](t, env.doWithToken(http.MethodGet, base+"/tasks/"+task1.ID, fx.Token, nil), http.StatusOK)
		if task.LeaseID == nil {
			t.Fatalf("task1 lost lease before handoff: %+v", task)
		}
		bad := env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/handoffs", fx.Token, map[string]any{
			"lease_id": *task.LeaseID,
			"outcome":  "success",
			"summary":  "done",
			"evidence": []string{"ci:green"},
			"complete": true,
		})
		assertError(t, bad, http.StatusBadRequest, "invalid_argument", "")

		wrongLease := env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/handoffs", fx.Token, map[string]any{
			"lease_id":  "lse_wrong",
			"outcome":   "success",
			"summary":   "done",
			"evidence":  []string{"ci:green"},
			"complete":  false,
			"to_status": "",
		})
		assertError(t, wrongLease, http.StatusConflict, "conflict", "")

		rec := env.doWithToken(http.MethodPost, base+"/tasks/"+task1.ID+"/handoffs", fx.Token, map[string]any{
			"lease_id":  *task.LeaseID,
			"outcome":   "success",
			"summary":   "Completed Task One",
			"evidence":  []string{"ci:green", "review:approved"},
			"complete":  true,
			"to_status": "done",
		})
		handoff := decodeBodyAt[work.Handoff](t, rec, http.StatusCreated)
		if handoff.TaskID != task1.ID || handoff.AuthorPrincipalID != fx.Owner.ID ||
			handoff.WorkspaceID != fx.Workspace.ID || handoff.LeaseID != *task.LeaseID ||
			len(handoff.Evidence) != 2 {
			t.Fatalf("handoff = %+v", handoff)
		}
		after := decodeBodyAt[work.Task](t, env.doWithToken(http.MethodGet, base+"/tasks/"+task1.ID, fx.Token, nil), http.StatusOK)
		if after.Status != "done" || after.LeaseID != nil || after.LeaseExpiresAt != nil {
			t.Fatalf("task after handoff = %+v", after)
		}
	})

	t.Run("time entries timers and stats", func(t *testing.T) {
		badDuration := env.doWithToken(http.MethodPost, base+"/time-entries", fx.Token, map[string]any{
			"duration_seconds": 0,
		})
		assertError(t, badDuration, http.StatusBadRequest, "invalid_argument", "")
		missingTask := env.doWithToken(http.MethodPost, base+"/time-entries", fx.Token, map[string]any{
			"task_id":          "tsk_00000000000000000000000000000000",
			"duration_seconds": 10,
		})
		assertError(t, missingTask, http.StatusNotFound, "not_found", "")

		entry := decodeBodyAt[work.TimeEntry](t, env.doWithToken(http.MethodPost, base+"/time-entries", fx.Token, map[string]any{
			"task_id":          task1.ID,
			"duration_seconds": 120,
			"started_at":       "2026-12-17T10:00:00Z",
			"notes":            "pairing",
		}), http.StatusCreated)
		if entry.Source != "manual" || entry.DurationSeconds != 120 || entry.ActorPrincipalID != fx.Owner.ID ||
			entry.ActorKind != "human" || entry.TaskID == nil || *entry.TaskID != task1.ID ||
			entry.EndedAt == nil {
			t.Fatalf("time entry = %+v", entry)
		}

		timer := decodeBodyAt[work.TimeEntry](t, env.doWithToken(http.MethodPost, base+"/timers/start", fx.Token, map[string]any{
			"task_id": task1.ID,
			"notes":   "live timer",
		}), http.StatusCreated)
		if timer.Source != "timer" || timer.EndedAt != nil || timer.DurationSeconds != 0 {
			t.Fatalf("started timer = %+v", timer)
		}
		secondTimer := env.doWithToken(http.MethodPost, base+"/timers/start", fx.Token, map[string]any{"notes": "duplicate"})
		assertError(t, secondTimer, http.StatusConflict, "conflict", "")

		stopped := decodeBodyAt[work.TimeEntry](t, env.doWithToken(http.MethodPost, base+"/timers/"+timer.ID+"/stop", fx.Token, nil), http.StatusOK)
		if stopped.EndedAt == nil || stopped.DurationSeconds < 1 {
			t.Fatalf("stopped timer = %+v", stopped)
		}
		secondStop := env.doWithToken(http.MethodPost, base+"/timers/"+timer.ID+"/stop", fx.Token, map[string]any{})
		assertError(t, secondStop, http.StatusConflict, "conflict", "")

		timer2 := decodeBodyAt[work.TimeEntry](t, env.doWithToken(http.MethodPost, base+"/timers/start", fx.Token, map[string]any{}), http.StatusCreated)
		badStopBody := env.doWithToken(http.MethodPost, base+"/timers/"+timer2.ID+"/stop", fx.Token, map[string]any{"bogus": true})
		assertError(t, badStopBody, http.StatusBadRequest, "invalid_argument", "")
		stopped2 := decodeBodyAt[work.TimeEntry](t, env.doWithToken(http.MethodPost, base+"/timers/"+timer2.ID+"/stop", fx.Token, map[string]any{}), http.StatusOK)
		if stopped2.EndedAt == nil {
			t.Fatalf("stopped2 = %+v", stopped2)
		}

		stats := decodeBodyAt[work.ProjectStats](t, env.doWithToken(http.MethodGet, base+"/stats", fx.Token, nil), http.StatusOK)
		if stats.ProjectID != fx.Project.ID || stats.TasksTotal != 3 ||
			stats.TasksByStatus["done"] != 1 || stats.TasksByStatus["todo"] != 2 ||
			stats.TasksByPriority["1"] != 1 || stats.TasksByPriority["2"] != 1 ||
			stats.HandoffsTotal != 1 || stats.TransitionsTotal != 2 ||
			stats.TrackedSecondsHuman < 122 || stats.TasksByStatus == nil || stats.TasksByPriority == nil {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("cross org denial", func(t *testing.T) {
		fxB := env.newProjectFixture("Work Beta")
		for _, tc := range []struct {
			method string
			target string
			body   any
		}{
			{http.MethodGet, base + "/workflow", nil},
			{http.MethodGet, base + "/tasks", nil},
			{http.MethodPost, base + "/tasks", map[string]any{"title": "stolen"}},
			{http.MethodGet, base + "/stats", nil},
		} {
			rec := env.doWithToken(tc.method, tc.target, fxB.Token, tc.body)
			assertError(t, rec, http.StatusNotFound, "not_found", "")
		}
	})
}
