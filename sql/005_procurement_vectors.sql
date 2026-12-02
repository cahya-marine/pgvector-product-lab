BEGIN;
SELECT pg_advisory_xact_lock(64230121);
ALTER TABLE procurement_items
    ADD COLUMN IF NOT EXISTS embedding vector(384),
    ADD COLUMN IF NOT EXISTS embedding_version text,
    ADD COLUMN IF NOT EXISTS embedding_retry_at timestamptz NOT NULL DEFAULT now();

DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='procurement_items'::regclass
                   AND conname='procurement_embedding_pair') THEN
        ALTER TABLE procurement_items ADD CONSTRAINT procurement_embedding_pair CHECK (
            (embedding IS NULL AND embedding_version IS NULL) OR
            (embedding IS NOT NULL AND embedding_version IS NOT NULL AND length(embedding_version)>0)
        );
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS procurement_embedding_hnsw ON procurement_items
    USING hnsw (embedding vector_cosine_ops) WHERE embedding IS NOT NULL;
CREATE INDEX IF NOT EXISTS procurement_embedding_pending ON procurement_items (embedding_retry_at,id)
    WHERE embedding IS NULL;
GRANT UPDATE (embedding, embedding_version, embedding_retry_at) ON procurement_items TO procurement_writer;
COMMIT;
