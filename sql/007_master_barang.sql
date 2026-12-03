BEGIN;
SELECT pg_advisory_xact_lock(64230120);
SELECT pg_advisory_xact_lock(64230121);

DO $$
BEGIN
IF to_regclass('public.master_barang') IS NULL THEN
    -- Keep existing internal IDs and SKU records, including manually entered items.
    ALTER TABLE procurement_items RENAME TO master_barang;
    ALTER TABLE master_barang DROP CONSTRAINT IF EXISTS procurement_items_catalog_asin_fkey;
    ALTER TABLE master_barang ADD COLUMN asin text,
        ADD COLUMN title text GENERATED ALWAYS AS (name) STORED,
        ADD COLUMN source text,
        ADD COLUMN source_sku text,
        ADD COLUMN source_url text,
        ADD COLUMN source_updated_at text,
        ADD COLUMN source_retrieved_at timestamptz,
        ADD COLUMN full_description text;

    -- Collapse a catalogue row into one identical SKU row. Different SKU
    -- variants remain distinct records; no user attributes are overwritten.
    WITH matches AS (
        SELECT DISTINCT ON (p.asin) p.asin,m.id
        FROM products p JOIN master_barang m ON m.catalog_asin=p.asin
        WHERE m.name=p.title AND m.category=p.category
          AND m.description=p.description AND m.price IS NOT DISTINCT FROM p.price
        ORDER BY p.asin,m.id
    )
    UPDATE master_barang m SET asin=matches.asin,
        embedding=COALESCE(m.embedding,p.embedding),
        embedding_version=COALESCE(m.embedding_version,
            (SELECT embedding_version FROM catalog_state WHERE singleton))
    FROM matches JOIN products p ON p.asin=matches.asin WHERE m.id=matches.id;

    INSERT INTO master_barang (asin,sku,name,family,family_key,material,material_key,
        category,description,price,embedding,embedding_version)
    SELECT p.asin,'CAT-' || p.asin,p.title,'','','','',p.category,p.description,p.price,
           p.embedding,(SELECT embedding_version FROM catalog_state WHERE singleton)
    FROM products p WHERE NOT EXISTS (SELECT 1 FROM master_barang m WHERE m.asin=p.asin);

    UPDATE master_barang SET asin='M' || lpad(id::text,9,'0') WHERE asin IS NULL;
    ALTER TABLE master_barang ALTER COLUMN asin SET NOT NULL,
        ADD CONSTRAINT master_barang_asin_unique UNIQUE (asin),
        ADD CONSTRAINT master_barang_asin_check CHECK (asin ~ '^[A-Z0-9]{10}$');

    IF to_regclass('public.marine_product_sources') IS NOT NULL THEN
        UPDATE master_barang m SET source='Wilhelmsen',source_sku=s.source_sku,
            source_url=s.source_url,source_updated_at=s.source_updated_at,
            source_retrieved_at=s.retrieved_at,full_description=s.full_description
        FROM marine_product_sources s WHERE m.asin=s.asin;
        DROP TABLE marine_product_sources;
    END IF;
    -- Every catalogue row must have survived before removing its old storage.
    IF EXISTS (SELECT 1 FROM products p WHERE NOT EXISTS (
        SELECT 1 FROM master_barang m WHERE m.asin=p.asin)) THEN
        RAISE EXCEPTION 'catalogue merge incomplete';
    END IF;
    DROP VIEW catalog_overview;
    DROP TABLE products;
    ALTER TABLE master_barang ADD CONSTRAINT master_barang_catalog_asin_fkey
        FOREIGN KEY (catalog_asin) REFERENCES master_barang(asin);
    ALTER SEQUENCE procurement_items_id_seq RENAME TO master_barang_id_seq;
END IF;
END $$;

CREATE OR REPLACE FUNCTION master_barang_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.asin IS NULL THEN
        NEW.asin := 'M' || lpad(NEW.id::text,9,'0');
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER master_barang_identity BEFORE INSERT ON master_barang
    FOR EACH ROW EXECUTE FUNCTION master_barang_identity();

-- A read-only projection keeps the search API compatible, without a second
-- product table. Pending embeddings become searchable as soon as they are ready.
CREATE OR REPLACE VIEW products AS
    SELECT asin,title,category,description,price,embedding,
        setweight(to_tsvector('english'::regconfig,asin || ' ' || sku || ' ' || name),'A') ||
        setweight(to_tsvector('english'::regconfig,description),'B') AS search_document
    FROM master_barang WHERE embedding IS NOT NULL;

ALTER TABLE master_barang ADD COLUMN IF NOT EXISTS search_document tsvector
    GENERATED ALWAYS AS (
        setweight(to_tsvector('english'::regconfig,asin || ' ' || sku || ' ' || name),'A') ||
        setweight(to_tsvector('english'::regconfig,description),'B')
    ) STORED;
CREATE OR REPLACE VIEW products AS
    SELECT asin,title,category,description,price,embedding,search_document
    FROM master_barang WHERE embedding IS NOT NULL;
CREATE INDEX IF NOT EXISTS products_hnsw ON master_barang
    USING hnsw ((embedding::halfvec(384)) halfvec_cosine_ops) WITH (m=16,ef_construction=64);
CREATE INDEX IF NOT EXISTS products_fts ON master_barang USING gin(search_document);
CREATE INDEX IF NOT EXISTS products_category_price ON master_barang(category,price);
CREATE INDEX IF NOT EXISTS products_price ON master_barang(price) WHERE price IS NOT NULL;

CREATE OR REPLACE VIEW catalog_overview AS
SELECT
    (SELECT count(*) FROM master_barang) AS committed_products,
    pg_indexes_size('public.master_barang'::regclass) AS index_bytes,
    COALESCE((SELECT published FROM catalog_state WHERE singleton),false) AS published,
    COALESCE((SELECT embedding_version FROM catalog_state WHERE singleton),'') AS embedding_version,
    ARRAY(SELECT DISTINCT category FROM master_barang ORDER BY category) AS categories,
    (SELECT seed_target FROM catalog_state WHERE singleton) AS seed_target,
    (SELECT COALESCE(jsonb_object_agg(category,total),'{}'::jsonb) FROM (
        SELECT category,count(*) AS total FROM master_barang GROUP BY category
    ) counts) AS category_counts;
GRANT SELECT ON master_barang,products,catalog_overview TO catalog_reader;
GRANT SELECT,INSERT ON master_barang TO procurement_writer;
GRANT UPDATE (embedding,embedding_version,embedding_retry_at) ON master_barang TO procurement_writer;
GRANT USAGE ON SEQUENCE master_barang_id_seq TO procurement_writer;
ANALYZE master_barang;
COMMIT;
