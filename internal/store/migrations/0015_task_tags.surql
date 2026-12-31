-- Project-scoped tag catalog with persistent colors.
DEFINE TABLE IF NOT EXISTS task_tag SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON task_tag TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON task_tag TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON task_tag TYPE string;
DEFINE FIELD IF NOT EXISTS project_id ON task_tag TYPE string;
DEFINE FIELD IF NOT EXISTS name ON task_tag TYPE string;
DEFINE FIELD IF NOT EXISTS color ON task_tag TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON task_tag TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON task_tag TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS task_tag_id_unique ON task_tag FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS task_tag_org_project_name_unique ON task_tag FIELDS org_id, project_id, name UNIQUE;
DEFINE INDEX IF NOT EXISTS task_tag_org_project ON task_tag FIELDS org_id, project_id;
