BEGIN;
SELECT pg_advisory_xact_lock(64230121);

-- Each internal SKU owns one master row. Several SKUs may describe the
-- same catalog product or share the same normalized specifications.
ALTER TABLE procurement_items DROP CONSTRAINT IF EXISTS procurement_unique_spec;
CREATE INDEX IF NOT EXISTS procurement_catalog_asin_lookup
    ON procurement_items (catalog_asin) WHERE catalog_asin IS NOT NULL;
DROP INDEX IF EXISTS procurement_catalog_asin_idx;
CREATE INDEX IF NOT EXISTS procurement_spec_lookup
    ON procurement_items (family_key, size_um, material_key, specification_key)
    WHERE size_um IS NOT NULL;

-- The catalog-only form sends empty legacy fields and a NULL dimension.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'procurement_items'::regclass
                   AND conname = 'procurement_optional_spec_fields') THEN
        ALTER TABLE procurement_items
            DROP CONSTRAINT IF EXISTS procurement_items_family_check,
            DROP CONSTRAINT IF EXISTS procurement_items_material_check,
            ADD CONSTRAINT procurement_optional_spec_fields CHECK (
                length(family) <= 80 AND length(material) <= 80
                AND (size_um IS NULL OR (family <> '' AND material <> ''))
            );
    END IF;
END $$;
COMMIT;
