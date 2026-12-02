\set ON_ERROR_STOP on
SELECT pg_advisory_lock(64230120);
\ir 001_catalog.sql
SELECT NOT EXISTS (
    SELECT FROM pg_attribute WHERE attrelid='products'::regclass AND attname='sku' AND NOT attisdropped
) AS needs_merge \gset
\if :needs_merge
\ir 002_procurement.sql
\ir 003_procurement_catalog_fields.sql
\ir 004_procurement_suggestions.sql
\ir 005_procurement_vectors.sql
\ir 006_unify_products.sql
\endif
SELECT pg_advisory_unlock(64230120);
