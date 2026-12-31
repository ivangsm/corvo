-- Interactive task detail fields and task comments.
-- Option fields accept NONE for pre-existing rows; required counters carry
-- MIGRATE EXISTING ROWS so the migration is valid on populated tables at
-- SurrealDB compatibility level 4.
DEFINE FIELD IF NOT EXISTS start_date ON task TYPE option<datetime> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS time_estimate_seconds ON task TYPE int DEFAULT 0
	MIGRATE EXISTING ROWS AS task_time_estimate_seconds_default_0 USING 0;
DEFINE FIELD IF NOT EXISTS sprint_points ON task TYPE int DEFAULT 0
	MIGRATE EXISTING ROWS AS task_sprint_points_default_0 USING 0;
DEFINE FIELD IF NOT EXISTS tags_json ON task TYPE option<string> DEFAULT NONE;

DEFINE TABLE IF NOT EXISTS task_comment SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS project_id ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS task_id ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS author_principal_id ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS author_kind ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS body ON task_comment TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON task_comment TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON task_comment TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS task_comment_id_unique ON task_comment FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS task_comment_org_project_task_created ON task_comment FIELDS org_id, project_id, task_id, created_at;
