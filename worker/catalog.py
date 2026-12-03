import argparse
import logging
import os
import re
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext

import psycopg
import pyarrow.parquet as pq
import requests
from huggingface_hub import hf_hub_download, list_repo_files
from psycopg import sql

from metadata import parquet_batches, product
from model import VERSION, Encoder
from store import add_upsert_arguments, load_products, save_products

REPO = "McAuley-Lab/Amazon-Reviews-2023"
REVISION = "cc1738074a1806e611755be24d10d9a7ee0926c4"
DATASET_VERSION = f"{REPO}@{REVISION}:metadata-v1"
LOCK_ID = 64230120
INDEXES = {
    "products_hnsw": "USING hnsw ((embedding::halfvec(384)) halfvec_cosine_ops) WITH (m=16, ef_construction=64)",
    "products_fts": "USING gin (search_document)",
    "products_category_price": "(category, price)",
    "products_price": "(price) WHERE price IS NOT NULL",
}
logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")


def hf_request(operation, *args, **kwargs):
    for attempt in range(4):
        try:
            return operation(*args, **kwargs)
        except requests.RequestException as exc:
            status = exc.response.status_code if exc.response is not None else None
            if attempt == 3 or (status is not None and status < 500 and status not in (408, 429)):
                raise
            logging.warning("Hugging Face request failed (%s); retrying", type(exc).__name__)
            time.sleep(2 ** (attempt + 1))


def stage_batch(db, category, shard, offset, records, vectors):
    with db.transaction(), db.cursor() as cursor:
        if records:
            cursor.execute("TRUNCATE product_stage")
            with cursor.copy("COPY product_stage (asin, title, category, description, price, embedding) FROM STDIN") as copy:
                for record, vector in zip(records, vectors, strict=True):
                    literal = "[" + ",".join(format(float(value), ".9g") for value in vector) + "]"
                    copy.write_row((*record[:-1], literal))
            cursor.execute("""
                INSERT INTO master_barang (asin, name, category, description, price, embedding, embedding_version, sku, family, family_key, material, material_key)
                SELECT DISTINCT ON (asin) asin, title, category, description, price, embedding, %s, 'CAT-' || asin, '','','',''
                FROM product_stage ORDER BY asin, line
                ON CONFLICT (asin) DO NOTHING
            """, (VERSION,))
            inserted = cursor.rowcount
        else:
            inserted = 0
        cursor.execute("""
            INSERT INTO import_checkpoint (category, shard, next_row, inserted)
            VALUES (%s, %s, %s, %s)
            ON CONFLICT (category, shard) DO UPDATE SET
                next_row = EXCLUDED.next_row,
                inserted = import_checkpoint.inserted + EXCLUDED.inserted
        """, (category, shard, offset, inserted))
    return inserted


def seed(db, args):
    categories = args.categories.split(",")
    if len(set(categories)) != len(categories) or any(not re.fullmatch(r"[A-Za-z0-9_]+", c) for c in categories):
        raise ValueError("categories must be distinct Hugging Face raw_meta names without the raw_meta_ prefix")
    if not len(categories) <= args.target <= 10_000_000 or not 1 <= args.batch <= 512:
        raise ValueError("invalid target or batch size")

    plan = db.execute("SELECT categories FROM catalog_state WHERE singleton").fetchone()[0]
    if plan is not None and plan != categories:
        raise ValueError("category order differs from the saved seed plan; use a new volume to change it")
    counts = {
        category: int(total)
        for category, total in db.execute("SELECT category, sum(inserted) FROM import_checkpoint GROUP BY category")
    }
    # Give each category a deterministic quota so a large category cannot take the whole target.
    base, remainder = divmod(args.target, len(categories))
    quotas = {category: base + (i < remainder) for i, category in enumerate(categories)}
    if any(total > quotas.get(category, 0) for category, total in counts.items()):
        raise ValueError("target/category split is below existing counts; use the original order with a higher target")
    db.execute(
        "UPDATE catalog_state SET categories = %s, seed_target = %s WHERE singleton",
        (categories, args.target),
    )
    if all(counts.get(category, 0) == quota for category, quota in quotas.items()):
        logging.info("target already reached: %d products", args.target)
        return

    shards = hf_request(list_repo_files, REPO, repo_type="dataset", revision=REVISION)
    sources = {
        category: sorted(path for path in shards if path.startswith(f"raw_meta_{category}/") and path.endswith(".parquet"))
        for category in categories
    }
    for category, paths in sources.items():
        if not paths:
            raise ValueError(f"no pinned Parquet shards found for {category}")

    db.execute("""
        CREATE TEMP TABLE product_stage (
            asin text, title text, category text, description text, price numeric(12,2),
            embedding vector(384), line bigint GENERATED ALWAYS AS IDENTITY
        )
    """)
    encoder = Encoder()
    inference_pool = ThreadPoolExecutor(max_workers=args.inference_workers) if args.inference_workers > 1 else nullcontext()
    with inference_pool as executor:
        import_shards(db, args, quotas, counts, sources, encoder, executor)


def import_shards(db, args, quotas, counts, sources, encoder, executor):
    run_start = time.monotonic()
    initial = sum(counts.values())
    total = initial
    next_report = total + 1000
    encode_seconds = write_seconds = fetch_seconds = 0.0
    for category, quota in quotas.items():
        done = int(counts.get(category, 0))
        if done >= quota:
            continue
        offsets = dict(db.execute("SELECT shard, next_row FROM import_checkpoint WHERE category = %s", (category,)).fetchall())
        for shard in sources[category]:
            if done >= quota:
                break
            offset = offsets.get(shard, 0)
            logging.info("source=%s offset=%d category=%d/%d", shard, offset, done, quota)
            fetch_start = time.monotonic()
            path = hf_request(hf_hub_download, REPO, shard, repo_type="dataset", revision=REVISION, cache_dir="/cache/data")
            fetch_seconds += time.monotonic() - fetch_start
            file = pq.ParquetFile(path)
            for batch in parquet_batches(file, offset, args.batch):
                rows = batch.to_pylist()
                position = 0
                while position < len(rows) and done < quota:
                    # Cap raw rows to the remaining quota, including when resuming mid-shard.
                    take = min(len(rows) - position, quota - done)
                    records = [record for row in rows[position:position + take] if (record := product(row, category))]
                    offset += take
                    position += take
                    encode_start = time.monotonic()
                    vectors = encoder.encode_catalog(
                        [record[-1] for record in records], args.inference_batch, executor
                    ) if records else []
                    write_start = time.monotonic()
                    encode_seconds += write_start - encode_start
                    inserted = stage_batch(db, category, shard, offset, records, vectors)
                    write_seconds += time.monotonic() - write_start
                    done += inserted
                    total += inserted
                    if total >= next_report:
                        elapsed = time.monotonic() - run_start
                        rate = (total - initial) / elapsed
                        logging.info(
                            "total=%d/%d rate=%.1f products/s estimated_remaining_min=%.1f "
                            "embedding_s=%.1f database_s=%.1f shard_fetch_s=%.1f",
                            total, args.target, rate, (args.target - total) / rate / 60,
                            encode_seconds, write_seconds, fetch_seconds,
                        )
                        next_report = total + 1000
                if done >= quota:
                    break
        if done < quota:
            raise RuntimeError(f"{category} exhausted: {done}/{quota} unique products; choose a different split on a fresh volume")
    logging.info("target reached: %d products in %.1fs", total, time.monotonic() - run_start)


def build_indexes(db):
    if not db.execute("SELECT EXISTS (SELECT 1 FROM products)").fetchone()[0]:
        raise ValueError("seed at least one product before building indexes")
    memory = int(os.getenv("INDEX_MEMORY_MB", "768"))
    workers = int(os.getenv("INDEX_WORKERS", "2"))
    if not 64 <= memory <= 32768 or not 0 <= workers <= 16:
        raise ValueError("invalid index memory/worker settings")
    db.execute("SELECT set_config('maintenance_work_mem', %s, false)", (f"{memory}MB",))
    db.execute("SELECT set_config('max_parallel_maintenance_workers', %s, false)", (str(workers),))
    for name, definition in INDEXES.items():
        state = db.execute(
            "SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass(%s)", (name,)
        ).fetchone()
        if state == (True,):
            continue
        db.execute("UPDATE catalog_state SET published = false WHERE singleton")
        if state is not None:
            db.execute(sql.SQL("DROP INDEX CONCURRENTLY {}").format(sql.Identifier(name)))
        start = time.monotonic()
        logging.info("building %s", name)
        db.execute(sql.SQL("CREATE INDEX CONCURRENTLY {} ON master_barang ").format(sql.Identifier(name)) + sql.SQL(definition))
        logging.info("built %s in %.1fs", name, time.monotonic() - start)
    db.execute("ANALYZE master_barang")
    db.execute("UPDATE catalog_state SET published = true WHERE singleton")
    logging.info("catalog published")


def main():
    parser = argparse.ArgumentParser()
    commands = parser.add_subparsers(dest="command", required=True)
    ingest = commands.add_parser("seed")
    ingest.add_argument("--target", type=int, default=2_000_000)
    ingest.add_argument("--batch", type=int, default=384)
    ingest.add_argument("--inference-batch", type=int, default=64)
    ingest.add_argument("--inference-workers", type=int, default=int(os.getenv("INGEST_INFERENCE_WORKERS", "1")))
    ingest.add_argument("--categories", default="Electronics,Home_and_Kitchen,Clothing_Shoes_and_Jewelry")
    commands.add_parser("index")
    upsert = commands.add_parser("upsert")
    add_upsert_arguments(upsert)
    args = parser.parse_args()
    if args.command == "seed" and not (1 <= args.inference_batch <= 512 and 1 <= args.inference_workers <= 8):
        parser.error("inference batch must be 1–512 and inference workers must be 1–8")

    dsn = getattr(args, "dsn", "")
    with psycopg.connect(dsn, autocommit=True, application_name=f"catalog-{args.command}") as db:
        if not db.execute("SELECT pg_try_advisory_lock(%s)", (LOCK_ID,)).fetchone()[0]:
            raise RuntimeError("catalog is locked by another seed, index or migration job")
        db.execute("""
            INSERT INTO catalog_state (dataset_revision, embedding_version)
            VALUES (%s, %s) ON CONFLICT DO NOTHING
        """, (DATASET_VERSION, VERSION))
        state = db.execute("SELECT dataset_revision, embedding_version FROM catalog_state WHERE singleton").fetchone()
        if state != (DATASET_VERSION, VERSION):
            raise RuntimeError("dataset/embedding version mismatch; rebuild on a new volume")
        if args.command == "seed":
            seed(db, args)
        elif args.command == "upsert":
            result = save_products(
                db,
                load_products(args.input),
                default_category=args.category,
                batch_size=args.batch,
                inference_batch=args.inference_batch,
                skip_invalid=args.skip_invalid,
                check_version=False,
            )
            logging.info(
                "upsert complete: processed=%d inserted=%d updated=%d skipped=%d",
                result.processed,
                result.inserted,
                result.updated,
                result.skipped,
            )
        else:
            build_indexes(db)


if __name__ == "__main__":
    main()
