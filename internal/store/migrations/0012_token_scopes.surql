-- Optional token access scopes stored as canonical JSON. Empty/none means the
-- token is unrestricted within its organization (legacy/admin behavior).
DEFINE FIELD IF NOT EXISTS scopes_json ON api_token TYPE string DEFAULT "[]";
