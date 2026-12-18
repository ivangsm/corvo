-- Corvo retrieval: memory chunks, full-text index, and vector embeddings.
-- API-facing identifiers are opaque strings, never engine record links.

DEFINE ANALYZER IF NOT EXISTS corvo_retrieval_simple TOKENIZERS blank,class,punct FILTERS lowercase,ascii;

DEFINE TABLE IF NOT EXISTS memory_chunk SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS project_id ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS memory_id ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS memory_key ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS revision_seq ON memory_chunk TYPE int;
DEFINE FIELD IF NOT EXISTS revision_hash ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS chunk_index ON memory_chunk TYPE int;
DEFINE FIELD IF NOT EXISTS text ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS token_estimate ON memory_chunk TYPE int;
DEFINE FIELD IF NOT EXISTS embedding_status ON memory_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON memory_chunk TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS memory_chunk_id_unique ON memory_chunk FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS memory_chunk_memory_chunk_unique ON memory_chunk FIELDS memory_id, chunk_index UNIQUE;
DEFINE INDEX IF NOT EXISTS memory_chunk_org_project_memory ON memory_chunk FIELDS org_id, project_id, memory_id;
DEFINE INDEX IF NOT EXISTS memory_chunk_org_project_key ON memory_chunk FIELDS org_id, project_id, memory_key;
DEFINE INDEX IF NOT EXISTS memory_chunk_text_fulltext ON memory_chunk FIELDS text FULLTEXT ANALYZER corvo_retrieval_simple BM25 HIGHLIGHTS;

DEFINE TABLE IF NOT EXISTS memory_chunk_vector SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS id ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS chunk_id ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS org_id ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS workspace_id ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS project_id ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS memory_id ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS memory_key ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS revision_seq ON memory_chunk_vector TYPE int;
DEFINE FIELD IF NOT EXISTS revision_hash ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS embedding ON memory_chunk_vector TYPE array<float>;
DEFINE FIELD IF NOT EXISTS embedding_model ON memory_chunk_vector TYPE string;
DEFINE FIELD IF NOT EXISTS dimensions ON memory_chunk_vector TYPE int;
DEFINE FIELD IF NOT EXISTS created_at ON memory_chunk_vector TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS memory_chunk_vector_id_unique ON memory_chunk_vector FIELDS id UNIQUE;
DEFINE INDEX IF NOT EXISTS memory_chunk_vector_chunk_id_unique ON memory_chunk_vector FIELDS chunk_id UNIQUE;
DEFINE INDEX IF NOT EXISTS memory_chunk_vector_org_project_memory ON memory_chunk_vector FIELDS org_id, project_id, memory_id;
DEFINE INDEX IF NOT EXISTS memory_chunk_vector_embedding_hnsw ON memory_chunk_vector FIELDS embedding HNSW DIMENSION 1536 DIST COSINE TYPE F32;
