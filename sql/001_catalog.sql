BEGIN;
SELECT pg_advisory_xact_lock(64230120);
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

CREATE TABLE IF NOT EXISTS products (
    asin text PRIMARY KEY CHECK (asin ~ '^[A-Z0-9]{10}$'),
    title text NOT NULL CHECK (length(title) > 0),
    category text NOT NULL,
    description text NOT NULL,
    price numeric(12,2) CHECK (price >= 0),
    embedding vector(384) NOT NULL,
    search_document tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('english'::regconfig, asin || ' ' || title), 'A') ||
        setweight(to_tsvector('english'::regconfig, description), 'B')
    ) STORED
);

CREATE TABLE IF NOT EXISTS catalog_state (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    dataset_revision text NOT NULL,
    embedding_version text NOT NULL,
    categories text[],
    published boolean NOT NULL DEFAULT false
);

ALTER TABLE catalog_state ADD COLUMN IF NOT EXISTS seed_target bigint CHECK (seed_target > 0);

CREATE TABLE IF NOT EXISTS import_checkpoint (
    category text NOT NULL,
    shard text NOT NULL,
    next_row bigint NOT NULL CHECK (next_row >= 0),
    inserted bigint NOT NULL CHECK (inserted >= 0),
    PRIMARY KEY (category, shard)
);

CREATE OR REPLACE VIEW catalog_overview AS
SELECT
    (SELECT COALESCE(sum(inserted), 0)::bigint FROM import_checkpoint) AS committed_products,
    pg_indexes_size('public.products'::regclass) AS index_bytes,
    COALESCE((SELECT published FROM catalog_state WHERE singleton), false) AS published,
    COALESCE((SELECT embedding_version FROM catalog_state WHERE singleton), '') AS embedding_version,
    COALESCE((SELECT categories FROM catalog_state WHERE singleton), ARRAY[]::text[]) AS categories,
    (SELECT seed_target FROM catalog_state WHERE singleton) AS seed_target,
    (SELECT COALESCE(jsonb_object_agg(category, products), '{}'::jsonb)
     FROM (SELECT category, sum(inserted)::bigint AS products FROM import_checkpoint GROUP BY category) AS counts) AS category_counts;

\getenv reader_password READER_PASSWORD
SELECT 'CREATE ROLE catalog_reader LOGIN'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'catalog_reader')
\gexec
SELECT format('ALTER ROLE catalog_reader PASSWORD %L', :'reader_password')
\gexec
GRANT CONNECT ON DATABASE catalog TO catalog_reader;
GRANT USAGE ON SCHEMA public TO catalog_reader;
GRANT SELECT ON products, catalog_state, catalog_overview TO catalog_reader;
COMMIT;
