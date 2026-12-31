package work

import (
	"testing"

	"github.com/ivangsm/corvo/internal/apperr"
)

func TestTaskTagsCatalogDefaultsCRUDAndTaskSync(t *testing.T) {
	f := newFixture(t)
	ctx := testContext(t)
	f.createStandardWorkflow(t)

	tags, err := f.svc.ListTaskTags(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListTaskTags: %v", err)
	}
	if len(tags) != len(RecommendedTaskTags) {
		t.Fatalf("default tags = %d, want %d", len(tags), len(RecommendedTaskTags))
	}
	again, err := f.svc.ListTaskTags(ctx, f.human, f.orgID, f.projectID)
	if err != nil || len(again) != len(tags) {
		t.Fatalf("ListTaskTags idempotent = %d err=%v", len(again), err)
	}

	custom, err := f.svc.CreateTaskTag(ctx, f.human, metaFor("tag_create"), CreateTaskTagInput{
		OrgID: f.orgID, WorkspaceID: f.wsID, ProjectID: f.projectID, Name: "customer", Color: "#22C55E",
	})
	if err != nil {
		t.Fatalf("CreateTaskTag: %v", err)
	}
	if custom.Name != "customer" || custom.Color != "#22c55e" || custom.ProjectID != f.projectID {
		t.Fatalf("custom tag = %+v", custom)
	}
	_, err = f.svc.CreateTaskTag(ctx, f.human, metaFor("tag_dup"), CreateTaskTagInput{
		OrgID: f.orgID, ProjectID: f.projectID, Name: "customer", Color: "#ffffff",
	})
	requireAppCode(t, err, apperr.CodeConflict)
	_, err = f.svc.CreateTaskTag(ctx, f.human, metaFor("tag_bad_color"), CreateTaskTagInput{
		OrgID: f.orgID, ProjectID: f.projectID, Name: "broken", Color: "red",
	})
	requireAppCode(t, err, apperr.CodeInvalidArgument)

	// Assign tags to a task; unknown tags get a catalog entry automatically.
	task := f.createTask(t, "Tagged task", 0)
	assigned := []string{"customer", "ad-hoc"}
	updated, err := f.svc.UpdateTask(ctx, f.human, metaFor("tag_assign"), UpdateTaskInput{
		OrgID: f.orgID, ProjectID: f.projectID, TaskID: task.ID, Tags: &assigned,
	})
	if err != nil || len(updated.Tags) != 2 || updated.Tags[1] != "ad-hoc" {
		t.Fatalf("assign tags = %+v err=%v", updated, err)
	}
	allTags, err := f.svc.ListTaskTags(ctx, f.human, f.orgID, f.projectID)
	if err != nil {
		t.Fatalf("ListTaskTags after assign: %v", err)
	}
	found := false
	for _, tag := range allTags {
		if tag.Name == "ad-hoc" && taskTagColorPattern.MatchString(tag.Color) {
			found = true
		}
	}
	if !found {
		t.Fatalf("ad-hoc tag was not auto-created with color: %+v", allTags)
	}

	// Rename and recolor rewrites tasks in the project.
	newName := "vip-customer"
	newColor := "#123456"
	renamed, err := f.svc.UpdateTaskTag(ctx, f.human, metaFor("tag_rename"), UpdateTaskTagInput{
		OrgID: f.orgID, ProjectID: f.projectID, TagID: custom.ID, Name: &newName, Color: &newColor,
	})
	if err != nil || renamed.Name != newName || renamed.Color != newColor {
		t.Fatalf("UpdateTaskTag = %+v err=%v", renamed, err)
	}
	reloaded, err := f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after rename: %v", err)
	}
	if len(reloaded.Tags) != 2 || reloaded.Tags[0] != newName {
		t.Fatalf("task tags after rename = %+v", reloaded.Tags)
	}

	// Deleting a tag strips it from tasks and the catalog.
	if err := f.svc.DeleteTaskTag(ctx, f.human, metaFor("tag_delete"), f.orgID, f.wsID, f.projectID, custom.ID); err != nil {
		t.Fatalf("DeleteTaskTag: %v", err)
	}
	reloaded, err = f.svc.GetTask(ctx, f.human, f.orgID, f.projectID, task.ID)
	if err != nil {
		t.Fatalf("GetTask after delete: %v", err)
	}
	if len(reloaded.Tags) != 1 || reloaded.Tags[0] != "ad-hoc" {
		t.Fatalf("task tags after delete = %+v", reloaded.Tags)
	}
	_, err = f.svc.UpdateTaskTag(ctx, f.human, metaFor("tag_update_missing"), UpdateTaskTagInput{
		OrgID: f.orgID, ProjectID: f.projectID, TagID: custom.ID, Color: &newColor,
	})
	requireAppCode(t, err, apperr.CodeNotFound)

	_, err = f.svc.ListTaskTags(ctx, f.otherActor, f.orgID, f.projectID)
	requireAppCode(t, err, apperr.CodeForbidden)
}
