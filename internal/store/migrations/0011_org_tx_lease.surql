-- Cross-process organization transaction lease. OrgTx acquires a per-organization
-- lease row before starting its interactive transaction and releases it after
-- commit/rollback/cancellation. A bounded expires_at (SurrealDB server time)
-- lets another replica reclaim an abandoned lease after a crash or timeout.
-- The lease reduces contention on outbox/audit sequence heads; SurrealDB
-- transaction OCC and the unique indexes remain the correctness backstop.
DEFINE TABLE IF NOT EXISTS org_tx_lock SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS owner ON org_tx_lock TYPE string;
DEFINE FIELD IF NOT EXISTS expires_at ON org_tx_lock TYPE datetime;
