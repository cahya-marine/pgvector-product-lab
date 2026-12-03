BEGIN;
SELECT pg_advisory_xact_lock(64230120);
ALTER TABLE catalog_state ADD COLUMN IF NOT EXISTS tuning_weights jsonb,
    ADD COLUMN IF NOT EXISTS tuning_report jsonb,
    ADD COLUMN IF NOT EXISTS tuning_updated_at timestamptz;
GRANT UPDATE (tuning_weights,tuning_report,tuning_updated_at) ON catalog_state TO procurement_writer;
GRANT SELECT ON catalog_state TO procurement_writer;
CREATE INDEX IF NOT EXISTS master_marine_normalized_fts ON master_barang USING gin (
    to_tsvector('english'::regconfig,regexp_replace(lower(name || ' ' || description),'[^[:alnum:]]+',' ','g'))
);
COMMIT;
