-- Corvo learning: structured capture observations, explicit feedback, mistake
-- records, and reviewable lesson candidates.
-- This migration intentionally stores only the observation/candidate layers;
-- canonical memory and privileged instructions live in other tables.
-- API-facing identifiers are opaque strings, never engine record links.

DEFINE TABLE IF NOT EXISTS capture_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON capture_event TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS project_id ON capture_event TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS source ON capture_event TYPE string ASSERT $value IN ['manual', 'automatic', 'mcp', 'cli', 'hook', 'task', 'session'];
DEFINE FIELD IF NOT EXISTS kind ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS summary ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS content ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS dedupe_hash ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS status ON capture_event TYPE string DEFAULT 'recorded' ASSERT $value IN ['recorded', 'candidate', 'discarded'];
DEFINE FIELD IF NOT EXISTS metadata_json ON capture_event TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS created_by ON capture_event TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON capture_event TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS capture_event_id_unique ON capture_event FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS capture_event_org_project_dedupe_created ON capture_event FIELDS org_id, project_id, dedupe_hash, created_at;
DEFINE INDEX IF NOT EXISTS capture_event_org_project_status_created ON capture_event FIELDS org_id, project_id, status, created_at;

DEFINE TABLE IF NOT EXISTS feedback_record SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON feedback_record TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS project_id ON feedback_record TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS target_type ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS target_id ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS actor_principal_id ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS actor_kind ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS outcome ON feedback_record TYPE string ASSERT $value IN ['accepted', 'rejected', 'corrected'];
DEFINE FIELD IF NOT EXISTS note ON feedback_record TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON feedback_record TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS feedback_record_id_unique ON feedback_record FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS feedback_record_org_project_target_created ON feedback_record FIELDS org_id, project_id, target_type, target_id, created_at;

DEFINE TABLE IF NOT EXISTS mistake_record SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON mistake_record TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS project_id ON mistake_record TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS task_id ON mistake_record TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS run_id ON mistake_record TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS reported_by_principal_id ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS reported_by_kind ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS root_cause ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS correction ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS recurrence_trigger ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS verification ON mistake_record TYPE string;
DEFINE FIELD IF NOT EXISTS status ON mistake_record TYPE string DEFAULT 'open' ASSERT $value IN ['open', 'resolved', 'verified', 'retired'];
DEFINE FIELD IF NOT EXISTS scope ON mistake_record TYPE string DEFAULT 'project' ASSERT $value IN ['project', 'workspace', 'org'];
DEFINE FIELD IF NOT EXISTS created_at ON mistake_record TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON mistake_record TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS mistake_record_id_unique ON mistake_record FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS mistake_record_org_project_status_created ON mistake_record FIELDS org_id, project_id, status, created_at;
DEFINE INDEX IF NOT EXISTS mistake_record_org_project_run ON mistake_record FIELDS org_id, project_id, run_id;

DEFINE TABLE IF NOT EXISTS lesson_candidate SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON lesson_candidate TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS project_id ON lesson_candidate TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS title ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS rule ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS condition_string ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS scope ON lesson_candidate TYPE string DEFAULT 'project' ASSERT $value IN ['project', 'workspace', 'org'];
DEFINE FIELD IF NOT EXISTS evidence_json ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS status ON lesson_candidate TYPE string DEFAULT 'proposed' ASSERT $value IN ['proposed', 'active', 'rejected', 'retired'];
DEFINE FIELD IF NOT EXISTS proposed_by ON lesson_candidate TYPE string;
DEFINE FIELD IF NOT EXISTS reviewed_by ON lesson_candidate TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS review_note ON lesson_candidate TYPE option<string> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS expires_at ON lesson_candidate TYPE option<datetime> DEFAULT NONE;
DEFINE FIELD IF NOT EXISTS created_at ON lesson_candidate TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON lesson_candidate TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS lesson_candidate_id_unique ON lesson_candidate FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS lesson_candidate_org_project_status ON lesson_candidate FIELDS org_id, project_id, status;
DEFINE INDEX IF NOT EXISTS lesson_candidate_org_status ON lesson_candidate FIELDS org_id, status;
