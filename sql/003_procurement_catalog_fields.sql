BEGIN;
SELECT pg_advisory_xact_lock(64230121);

ALTER TABLE procurement_items
    ADD COLUMN IF NOT EXISTS category text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS description text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS price numeric(12,2) CHECK (price >= 0),
    ADD COLUMN IF NOT EXISTS catalog_asin text REFERENCES products (asin),
    ALTER COLUMN size_um DROP NOT NULL,
    DROP CONSTRAINT IF EXISTS procurement_items_name_check,
    ADD CONSTRAINT procurement_items_name_check CHECK (length(name) BETWEEN 1 AND 500);

CREATE INDEX IF NOT EXISTS procurement_name_idx
    ON procurement_items (lower(btrim(name)));

COMMIT;
