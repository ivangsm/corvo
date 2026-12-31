-- Manual task ordering inside a project (list drag-and-drop).
-- Existing rows default to 0 so current created_at ordering is preserved.
-- MIGRATE EXISTING ROWS is required by SurrealDB compatibility level 4 when a
-- non-optional field is added to a SCHEMAFULL table that already has rows.
DEFINE FIELD IF NOT EXISTS position ON task TYPE int DEFAULT 0
	MIGRATE EXISTING ROWS AS task_position_default_0 USING 0;
