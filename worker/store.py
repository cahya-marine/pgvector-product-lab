import argparse
import csv
import json
import logging
import math
import re
from dataclasses import dataclass
from decimal import Decimal
from pathlib import Path
from typing import Iterable, Mapping, Sequence

import psycopg

from metadata import ASIN, clean, price_value
from model import DIMENSIONS, VERSION, Encoder

CATEGORY_PATTERN = re.compile(r"^[A-Za-z0-9_]{1,80}$")
UPSERT_STAGE_SQL = """
    CREATE TEMP TABLE IF NOT EXISTS product_upsert_stage (
        asin text,
        title text,
        category text,
        description text,
        price numeric(12,2),
        embedding vector(384),
        line bigint GENERATED ALWAYS AS IDENTITY
    )
"""
UPSERT_PRODUCTS_SQL = """
    INSERT INTO master_barang (asin, name, category, description, price, embedding, embedding_version, sku, family, family_key, material, material_key)
    SELECT DISTINCT ON (asin) asin, title, category, description, price, embedding, %s,
        CASE WHEN asin ~ '^WSS0[0-9]{6}$' THEN 'WSS-' || right(asin,6) ELSE 'CAT-' || asin END,
        '','','',''
    FROM product_upsert_stage
    ORDER BY asin, line DESC
    ON CONFLICT (asin) DO UPDATE SET
        name = EXCLUDED.name,
        category = EXCLUDED.category,
        description = EXCLUDED.description,
        price = EXCLUDED.price,
        embedding = EXCLUDED.embedding,
        embedding_version = EXCLUDED.embedding_version
    RETURNING (xmax = 0) AS inserted
"""


@dataclass(frozen=True)
class ProductRecord:
    asin: str
    title: str
    category: str
    description: str
    price: Decimal | None
    embedding_text: str


@dataclass
class SaveResult:
    processed: int = 0
    inserted: int = 0
    updated: int = 0
    skipped: int = 0


def prepare_product(row: Mapping[str, object], default_category: str | None = None) -> ProductRecord:
    raw_asin = row.get("asin") if row.get("asin") is not None else row.get("parent_asin")
    asin = clean(str(raw_asin) if raw_asin is not None else "").upper()
    if not ASIN.fullmatch(asin):
        raise ValueError(f"invalid asin: {raw_asin!r} (expected 10 uppercase alphanumeric characters)")

    raw_title = row.get("title")
    title = clean(str(raw_title) if raw_title is not None else "")[:500]
    if not title:
        raise ValueError(f"product {asin}: title is required")

    raw_category = row.get("category")
    category = clean(str(raw_category) if raw_category not in (None, "") else (default_category or ""))
    if not CATEGORY_PATTERN.fullmatch(category):
        raise ValueError(f"product {asin}: invalid category {category!r}")

    parts: list[str] = []
    for field in ("features", "description"):
        items = row.get(field)
        if items is None:
            continue
        if isinstance(items, str):
            items = [items]
        elif not isinstance(items, Iterable):
            items = [str(items)]
        for item in items:
            if item is None:
                continue
            if text := clean(str(item)):
                parts.append(text)
    description = " ".join(parts)[:1500]

    raw_price = row.get("price")
    price = None if raw_price in (None, "") else price_value(raw_price)
    if raw_price not in (None, "") and price is None:
        raise ValueError(f"product {asin}: invalid price {raw_price!r}")

    embedding_text = f"{title}. {category.replace('_', ' ')}. {description[:320]}"
    return ProductRecord(
        asin=asin,
        title=title,
        category=category,
        description=description,
        price=price,
        embedding_text=embedding_text,
    )


def vector_literal(vector: Sequence[float]) -> str:
    values = [float(value) for value in vector]
    if len(values) != DIMENSIONS:
        raise ValueError(f"expected {DIMENSIONS} embedding dimensions, got {len(values)}")
    if not all(math.isfinite(value) for value in values):
        raise ValueError("embedding contains a non-finite number")
    if not any(value != 0.0 for value in values):
        raise ValueError("embedding has zero magnitude")
    return "[" + ",".join(format(value, ".9g") for value in values) + "]"


def load_products(path: str | Path) -> list[dict[str, object]]:
    file_path = Path(path)
    suffix = file_path.suffix.lower()
    if suffix == ".json":
        data = json.loads(file_path.read_text(encoding="utf-8"))
        if isinstance(data, dict):
            return [data]
        if not isinstance(data, list) or not all(isinstance(item, dict) for item in data):
            raise ValueError("JSON file must contain an object or array of objects")
        return data
    if suffix in (".jsonl", ".ndjson"):
        rows: list[dict[str, object]] = []
        with file_path.open("r", encoding="utf-8") as handle:
            for line_no, line in enumerate(handle, start=1):
                stripped = line.strip()
                if not stripped:
                    continue
                item = json.loads(stripped)
                if not isinstance(item, dict):
                    raise ValueError(f"line {line_no}: expected JSON object")
                rows.append(item)
        return rows
    if suffix == ".csv":
        with file_path.open("r", encoding="utf-8-sig", newline="") as handle:
            return [dict(row) for row in csv.DictReader(handle)]
    raise ValueError(f"unsupported file format: {suffix!r} (use .json, .jsonl, .ndjson, or .csv)")


def verify_embedding_version(db) -> None:
    with db.transaction():
        row = db.execute("SELECT embedding_version FROM catalog_state WHERE singleton").fetchone()
    if row and row[0] != VERSION:
        raise RuntimeError(
            f"embedding version mismatch: database has {row[0]!r}, encoder produces {VERSION!r}"
        )


def upsert_products(
    db,
    records: Sequence[ProductRecord],
    vectors: Sequence[Sequence[float]],
) -> tuple[int, int]:
    if len(records) != len(vectors):
        raise ValueError("records and vectors must have the same length")
    if not records:
        return 0, 0

    literals = [vector_literal(vector) for vector in vectors]
    with db.transaction(), db.cursor() as cursor:
        cursor.execute(UPSERT_STAGE_SQL)
        cursor.execute("TRUNCATE product_upsert_stage")
        with cursor.copy(
            "COPY product_upsert_stage (asin, title, category, description, price, embedding) FROM STDIN"
        ) as copy:
            for record, literal in zip(records, literals, strict=True):
                copy.write_row((
                    record.asin,
                    record.title,
                    record.category,
                    record.description,
                    record.price,
                    literal,
                ))
        rows = cursor.execute(UPSERT_PRODUCTS_SQL, (VERSION,)).fetchall()

    inserted = sum(1 for (is_inserted,) in rows if is_inserted)
    updated = len(rows) - inserted
    return inserted, updated


def save_products(
    db,
    rows: Iterable[Mapping[str, object]],
    *,
    encoder: Encoder | None = None,
    default_category: str | None = None,
    batch_size: int = 384,
    inference_batch: int = 64,
    skip_invalid: bool = False,
    check_version: bool = True,
) -> SaveResult:
    if not 1 <= batch_size <= 2048:
        raise ValueError("batch_size must be between 1 and 2048")
    if not 1 <= inference_batch <= 512:
        raise ValueError("inference_batch must be between 1 and 512")

    if check_version:
        verify_embedding_version(db)

    active_encoder = encoder or Encoder()
    result = SaveResult()
    batch: list[ProductRecord] = []

    def flush() -> None:
        if not batch:
            return
        # Deduplicate within the batch keeping the latest entry per ASIN so we do not encode stale duplicates.
        deduped = list({record.asin: record for record in batch}.values())
        vectors = active_encoder.encode_catalog(
            [record.embedding_text for record in deduped],
            inference_batch,
        )
        inserted, updated = upsert_products(db, deduped, vectors)
        result.inserted += inserted
        result.updated += updated
        batch.clear()

    for row in rows:
        try:
            record = prepare_product(row, default_category=default_category)
        except ValueError as exc:
            if not skip_invalid:
                raise
            logging.warning("skipping invalid product row: %s", exc)
            result.skipped += 1
            continue
        batch.append(record)
        result.processed += 1
        if len(batch) >= batch_size:
            flush()

    flush()
    return result


def add_upsert_arguments(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("input", help="Path to .json, .jsonl, .ndjson, or .csv product file")
    parser.add_argument("--category", default=None, help="Default category when omitted in rows")
    parser.add_argument("--batch", type=int, default=384, help="Database upsert batch size")
    parser.add_argument("--inference-batch", type=int, default=64, help="ONNX inference batch size")
    parser.add_argument("--skip-invalid", action="store_true", help="Skip invalid rows instead of aborting")
    parser.add_argument("--dsn", default="", help="Optional PostgreSQL connection string (defaults to PG* env vars)")


def run_upsert_cli(args: argparse.Namespace) -> SaveResult:
    rows = load_products(args.input)
    with psycopg.connect(args.dsn, autocommit=True, application_name="catalog-upsert") as db:
        result = save_products(
            db,
            rows,
            default_category=args.category,
            batch_size=args.batch,
            inference_batch=args.inference_batch,
            skip_invalid=args.skip_invalid,
        )
    logging.info(
        "upsert complete: processed=%d inserted=%d updated=%d skipped=%d",
        result.processed,
        result.inserted,
        result.updated,
        result.skipped,
    )
    return result


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    parser = argparse.ArgumentParser(description="Validate, embed, and upsert products into PostgreSQL")
    add_upsert_arguments(parser)
    run_upsert_cli(parser.parse_args())


if __name__ == "__main__":
    main()
