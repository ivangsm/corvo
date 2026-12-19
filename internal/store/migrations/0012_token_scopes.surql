-- Optional token access scopes stored as canonical JSON. Empty/none means the
-- token is unrestricted within its organization (legacy/admin behavior).
-- option<string> keeps existing SCHEMAFULL api_token rows valid (NONE is
-- projected as [] by queries and decoded as an empty scope list).
DEFINE FIELD IF NOT EXISTS scopes_json ON api_token TYPE option<string> DEFAULT "[]";
