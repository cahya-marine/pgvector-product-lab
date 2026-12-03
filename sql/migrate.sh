#!/bin/sh
set -eu
if [ "$(psql -X -Atqc "SELECT to_regclass('public.master_barang') IS NOT NULL")" = "f" ]; then
    for migration in /sql/001_catalog.sql /sql/002_procurement.sql /sql/003_procurement_catalog_fields.sql /sql/004_procurement_suggestions.sql /sql/005_procurement_vectors.sql /sql/006_external_catalog_counts.sql; do
        psql -X -v ON_ERROR_STOP=1 -f "$migration"
    done
fi
psql -X -v ON_ERROR_STOP=1 -f /sql/007_master_barang.sql
psql -X -v ON_ERROR_STOP=1 -f /sql/008_catalog_tuning.sql
psql -X -v ON_ERROR_STOP=1 -f /sql/009_item_spelling.sql
