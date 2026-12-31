-- Index on the backfilled task position column. Kept out of migration 0013
-- because SurrealDB compatibility level 4 requires a MIGRATE EXISTING ROWS
-- migration to commit before building an index over the migrated table.
DEFINE INDEX IF NOT EXISTS task_org_project_status_position ON task FIELDS org_id, project_id, status, position;
