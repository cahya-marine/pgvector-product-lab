-- Run with psql -X -v ON_ERROR_STOP=1. This uses a known product's vector.
SELECT embedding::text AS query_vector FROM products WHERE category = 'Electronics' ORDER BY asin LIMIT 1
\gset
BEGIN READ ONLY;
SET LOCAL hnsw.ef_search = 100;
SET LOCAL hnsw.iterative_scan = strict_order;
SET LOCAL statement_timeout = '60s';

\echo 'Unfiltered ANN (look for products_hnsw in the plan)'
EXPLAIN (ANALYZE, BUFFERS)
SELECT asin FROM products
ORDER BY embedding::halfvec(384) <=> (:'query_vector')::halfvec(384) LIMIT 100;

\echo 'Filtered ANN (planner can prefer B-tree plus sort)'
EXPLAIN (ANALYZE, BUFFERS)
SELECT asin FROM products
WHERE category = 'Electronics' AND price <= 100
ORDER BY embedding::halfvec(384) <=> (:'query_vector')::halfvec(384) LIMIT 100;

\echo 'Full-precision exact search'
EXPLAIN (ANALYZE, BUFFERS)
SELECT asin FROM products
ORDER BY embedding <=> (:'query_vector')::vector, asin LIMIT 10;

\echo 'Lexical search'
EXPLAIN (ANALYZE, BUFFERS)
SELECT asin FROM products
WHERE search_document @@ websearch_to_tsquery('english', 'wireless headphones')
ORDER BY ts_rank_cd(search_document, websearch_to_tsquery('english', 'wireless headphones')) DESC
LIMIT 100;
ROLLBACK;
