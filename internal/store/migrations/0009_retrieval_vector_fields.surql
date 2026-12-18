-- Retrieval vector denormalization for single-round-trip hit hydration.

DEFINE FIELD IF NOT EXISTS chunk_index ON memory_chunk_vector TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS text ON memory_chunk_vector TYPE string DEFAULT '';
