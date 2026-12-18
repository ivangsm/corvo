-- Single-use bootstrap governance lock. The fixed-id record is created in the
-- same transaction as the first organization; concurrent bootstrap attempts
-- collide on the unique id and roll back.
DEFINE TABLE IF NOT EXISTS system_lock SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON system_lock TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON system_lock TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS system_lock_id_unique ON system_lock FIELDS id UNIQUE;
