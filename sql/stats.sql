SELECT version(), (SELECT extversion FROM pg_extension WHERE extname = 'vector') AS pgvector;
TABLE catalog_state;
SELECT category, sum(inserted) AS committed_products FROM import_checkpoint GROUP BY category ORDER BY category;
SELECT pg_size_pretty(pg_table_size('master_barang')) AS table_size,
       pg_size_pretty(pg_indexes_size('master_barang')) AS indexes_size,
       pg_size_pretty(pg_total_relation_size('master_barang')) AS total_size;
SELECT c.relname AS index_name, i.indisvalid AS valid, pg_size_pretty(pg_relation_size(c.oid)) AS size
FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
WHERE i.indrelid = 'master_barang'::regclass ORDER BY c.relname;
SELECT pid, command, phase, blocks_done, blocks_total, tuples_done, tuples_total
FROM pg_stat_progress_create_index WHERE relid = 'master_barang'::regclass;
