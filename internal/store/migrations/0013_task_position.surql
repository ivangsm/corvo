-- Manual task ordering inside a project (list drag-and-drop).
-- Existing rows default to 0 so current created_at ordering is preserved.
DEFINE FIELD IF NOT EXISTS position ON task TYPE int DEFAULT 0;
DEFINE INDEX IF NOT EXISTS task_org_project_status_position ON task FIELDS org_id, project_id, status, position;
