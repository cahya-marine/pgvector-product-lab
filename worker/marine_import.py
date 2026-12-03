"""Embed and import a collected marine dataset into the single master_barang table."""
import argparse
import json
import logging
from pathlib import Path

import psycopg

from catalog import DATASET_VERSION, LOCK_ID, build_indexes
from model import VERSION
from store import load_products, save_products


def ingest(directory):
    directory = Path(directory)
    manifest = json.loads((directory / "manifest.json").read_text())
    if not manifest.get("complete") or not manifest.get("unique_skus"):
        raise ValueError("collection is incomplete; rerun marine-fetch before importing")
    rows = load_products(directory / "products.jsonl")
    if len(rows) != manifest["unique_skus"]:
        raise ValueError("manifest count does not match dataset")
    for row in rows:
        sku = row["source_sku"]
        if row["asin"] != "WSS0" + sku or row["sku"] != "WSS-" + sku:
            raise ValueError("invalid marine product identity")
    with psycopg.connect("", autocommit=True, application_name="marine-import") as db:
        if not db.execute("SELECT pg_try_advisory_lock(%s)", (LOCK_ID,)).fetchone()[0]:
            raise RuntimeError("another catalog job is running")
        db.execute("INSERT INTO catalog_state (dataset_revision, embedding_version) VALUES (%s,%s) ON CONFLICT DO NOTHING",
                   (DATASET_VERSION, VERSION))
        result = save_products(db, rows)
        # Supplier provenance lives on the same master row as its SKU and vector.
        with db.transaction():
            with db.cursor() as cursor:
                cursor.executemany("""UPDATE master_barang SET source='Wilhelmsen',
                    source_sku=%s,source_url=%s,source_updated_at=%s,source_retrieved_at=%s,
                    full_description=%s WHERE asin=%s""",
                    [(r["source_sku"], r["source_url"], r.get("source_updated_at"),
                      manifest["retrieved_at"], r["description"], r["asin"]) for r in rows])
        build_indexes(db)
        counts = db.execute("""SELECT count(*), count(*) FILTER (WHERE vector_dims(p.embedding)=384)
            FROM master_barang p WHERE source='Wilhelmsen'""").fetchone()
        logging.info("Marine import: inserted=%d updated=%d master_barang=%d vectors=%d",
                     result.inserted, result.updated, *counts)


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory")
    ingest(parser.parse_args().directory)
