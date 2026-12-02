BEGIN;
SELECT pg_advisory_xact_lock(64230120);
SELECT pg_advisory_xact_lock(64230121);
LOCK TABLE products, procurement_items IN ACCESS EXCLUSIVE MODE;

-- Reserve old procurement receipt IDs. Existing catalog rows receive IDs above them.
DO $$
DECLARE first_catalog_id bigint;
BEGIN
    SELECT coalesce(max(id),0)+1 INTO first_catalog_id FROM procurement_items;
    EXECUTE format('ALTER TABLE products ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY (START WITH %s)', first_catalog_id);
END $$;

ALTER TABLE procurement_items DROP CONSTRAINT procurement_items_catalog_asin_fkey;
ALTER TABLE products DROP CONSTRAINT products_pkey;
ALTER TABLE products
    ADD PRIMARY KEY (id),
    ADD UNIQUE (asin),
    ALTER COLUMN asin DROP NOT NULL,
    ALTER COLUMN embedding DROP NOT NULL,
    ADD COLUMN sku text UNIQUE CHECK (sku ~ '^[A-Z0-9][A-Z0-9._/-]{0,63}$'),
    ADD COLUMN catalog_asin text REFERENCES products(asin),
    ADD COLUMN family text NOT NULL DEFAULT '',
    ADD COLUMN family_key text NOT NULL DEFAULT '',
    ADD COLUMN size_um bigint CHECK (size_um BETWEEN 1 AND 1000000000),
    ADD COLUMN material text NOT NULL DEFAULT '',
    ADD COLUMN material_key text NOT NULL DEFAULT '',
    ADD COLUMN specification text NOT NULL DEFAULT '',
    ADD COLUMN specification_key text NOT NULL DEFAULT '',
    ADD COLUMN variant_reason text NOT NULL DEFAULT '',
    ADD COLUMN created_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN embedding_version text,
    ADD COLUMN embedding_retry_at timestamptz NOT NULL DEFAULT now(),
    ADD CHECK ((asin IS NULL) <> (sku IS NULL)),
    ADD CHECK (sku IS NOT NULL OR (embedding IS NOT NULL AND catalog_asin IS NULL)),
    ADD CHECK (sku IS NULL OR ((embedding IS NULL) = (embedding_version IS NULL)));

INSERT INTO products (id,sku,title,category,description,price,catalog_asin,family,family_key,
    size_um,material,material_key,specification,specification_key,variant_reason,created_at,
    embedding,embedding_version,embedding_retry_at)
OVERRIDING SYSTEM VALUE
SELECT id,sku,name,category,description,price,catalog_asin,family,family_key,size_um,material,material_key,
    specification,specification_key,variant_reason,created_at,embedding,embedding_version,embedding_retry_at
FROM procurement_items;

DROP TABLE procurement_items;
CREATE INDEX products_master_recent ON products (id DESC) WHERE sku IS NOT NULL;
CREATE INDEX products_master_name ON products (lower(btrim(title))) WHERE sku IS NOT NULL;
CREATE INDEX products_master_asin ON products (catalog_asin) WHERE catalog_asin IS NOT NULL;
CREATE INDEX products_master_specs ON products (family_key,size_um,material_key,specification_key) WHERE size_um IS NOT NULL;
CREATE INDEX products_master_pending ON products (embedding_retry_at,id) WHERE sku IS NOT NULL AND embedding IS NULL;
CREATE INDEX products_master_cosine ON products USING hnsw (embedding vector_cosine_ops)
    WHERE sku IS NOT NULL AND embedding IS NOT NULL;
GRANT SELECT ON products TO procurement_writer;
GRANT INSERT (sku,title,category,description,price,catalog_asin,family,family_key,size_um,material,material_key,
    specification,specification_key,variant_reason,embedding,embedding_version) ON products TO procurement_writer;
GRANT UPDATE (embedding,embedding_version,embedding_retry_at) ON products TO procurement_writer;
GRANT USAGE ON SEQUENCE products_id_seq TO procurement_writer;
COMMIT;
