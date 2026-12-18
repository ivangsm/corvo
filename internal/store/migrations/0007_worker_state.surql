-- Corvo background worker durable cursors.
-- Outbox sequence numbers are per organization, so cursors are scoped to
-- (worker, org_id). Identifiers are opaque strings, never engine record links.

DEFINE TABLE IF NOT EXISTS worker_cursor SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON worker_cursor TYPE string;
DEFINE FIELD IF NOT EXISTS worker ON worker_cursor TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON worker_cursor TYPE string;
DEFINE FIELD IF NOT EXISTS last_sequence ON worker_cursor TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS updated_at ON worker_cursor TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS worker_cursor_id_unique ON worker_cursor FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS worker_cursor_worker_org_unique ON worker_cursor FIELDS worker, org_id UNIQUE;
DEFINE INDEX IF NOT EXISTS worker_cursor_worker ON worker_cursor FIELDS worker;
