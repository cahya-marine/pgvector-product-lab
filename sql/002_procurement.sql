BEGIN;
SELECT pg_advisory_xact_lock(64230121);

CREATE TABLE IF NOT EXISTS procurement_items (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sku text NOT NULL UNIQUE CHECK (sku ~ '^[A-Z0-9][A-Z0-9._/-]{0,63}$'),
    name text NOT NULL CHECK (length(name) BETWEEN 1 AND 160),
    family text NOT NULL CHECK (length(family) BETWEEN 1 AND 80),
    family_key text NOT NULL,
    size_um bigint NOT NULL CHECK (size_um BETWEEN 1 AND 1000000000),
    material text NOT NULL CHECK (length(material) BETWEEN 1 AND 80),
    material_key text NOT NULL,
    specification text NOT NULL DEFAULT '' CHECK (length(specification) <= 160),
    specification_key text NOT NULL DEFAULT '',
    variant_reason text NOT NULL DEFAULT '' CHECK (length(variant_reason) <= 300),
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT procurement_unique_spec UNIQUE (family_key, size_um, material_key, specification_key)
);

\getenv procurement_password PROCUREMENT_DB_PASSWORD
SELECT 'CREATE ROLE procurement_writer LOGIN' WHERE NOT EXISTS (
    SELECT FROM pg_roles WHERE rolname = 'procurement_writer'
)
\gexec
SELECT format('ALTER ROLE procurement_writer PASSWORD %L', :'procurement_password')
\gexec
GRANT CONNECT ON DATABASE catalog TO procurement_writer;
GRANT USAGE ON SCHEMA public TO procurement_writer;
GRANT SELECT, INSERT ON procurement_items TO procurement_writer;
GRANT USAGE ON SEQUENCE procurement_items_id_seq TO procurement_writer;
GRANT SELECT ON procurement_items TO catalog_reader;
COMMIT;
