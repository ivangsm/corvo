-- Corvo hardening: audit hash format version, versioned instruction
-- acknowledgements, and composite indexes supporting bounded list/queue/stats
-- queries.

DEFINE FIELD IF NOT EXISTS hash_version ON audit_event TYPE option<string> DEFAULT NONE;

DEFINE FIELD IF NOT EXISTS version ON instruction_ack TYPE int DEFAULT 1;
UPDATE instruction_ack SET version = 1 WHERE version = NONE OR version = 0;
REMOVE INDEX IF EXISTS instruction_ack_instruction_principal_unique ON instruction_ack;
DEFINE INDEX IF NOT EXISTS instruction_ack_instruction_principal_version_unique ON instruction_ack FIELDS instruction_id, principal_id, version UNIQUE;

DEFINE INDEX IF NOT EXISTS outbox_event_org_project_sequence ON outbox_event FIELDS org_id, project_id, sequence;
DEFINE INDEX IF NOT EXISTS task_transition_org_project_created ON task_transition FIELDS org_id, project_id, created_at;
DEFINE INDEX IF NOT EXISTS conflict_record_org_state_created ON conflict_record FIELDS org_id, state, created_at;
DEFINE INDEX IF NOT EXISTS confirmation_record_org_state_review_created ON confirmation_record FIELDS org_id, state, review_state, created_at;
