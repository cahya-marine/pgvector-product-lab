BEGIN;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE INDEX IF NOT EXISTS master_barang_spelling_name ON master_barang
    USING gist (lower(name) gist_trgm_ops);
CREATE INDEX IF NOT EXISTS master_barang_spelling_sku ON master_barang
    USING gist (regexp_replace(lower(sku), '[^a-z0-9]', '', 'g') gist_trgm_ops);
COMMIT;
