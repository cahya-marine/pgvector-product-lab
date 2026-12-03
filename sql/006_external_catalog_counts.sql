BEGIN;
SELECT pg_advisory_xact_lock(64230120);
CREATE TABLE IF NOT EXISTS external_catalog_counts (
    source text NOT NULL,
    category text NOT NULL,
    products bigint NOT NULL CHECK (products >= 0),
    PRIMARY KEY (source, category)
);
CREATE OR REPLACE VIEW catalog_overview AS
WITH counts AS (
    SELECT category, sum(products)::bigint AS products FROM (
        SELECT category, inserted AS products FROM import_checkpoint
        UNION ALL
        SELECT category, products FROM external_catalog_counts
    ) all_counts GROUP BY category
)
SELECT
    (SELECT COALESCE(sum(products), 0)::bigint FROM counts) AS committed_products,
    pg_indexes_size('public.products'::regclass) AS index_bytes,
    COALESCE((SELECT published FROM catalog_state WHERE singleton), false) AS published,
    COALESCE((SELECT embedding_version FROM catalog_state WHERE singleton), '') AS embedding_version,
    ARRAY(SELECT DISTINCT category FROM (
        SELECT unnest(categories) AS category FROM catalog_state WHERE singleton
        UNION SELECT category FROM external_catalog_counts
    ) categories ORDER BY category) AS categories,
    (SELECT seed_target FROM catalog_state WHERE singleton) AS seed_target,
    (SELECT COALESCE(jsonb_object_agg(category, products), '{}'::jsonb) FROM counts) AS category_counts;
GRANT SELECT ON external_catalog_counts TO catalog_reader;
COMMIT;
