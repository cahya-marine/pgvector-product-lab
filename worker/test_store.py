import json
import tempfile
import unittest
from contextlib import nullcontext
from decimal import Decimal
from pathlib import Path

from metadata import product as metadata_product
from model import DIMENSIONS, VERSION
from store import (
    SaveResult,
    load_products,
    prepare_product,
    save_products,
    upsert_products,
    vector_literal,
)


class FakeEncoder:
    def __init__(self):
        self.calls: list[list[str]] = []

    def encode_catalog(self, texts, inference_batch, executor=None):
        self.calls.append(list(texts))
        vectors = []
        for idx, _ in enumerate(texts, start=1):
            vec = [0.0] * DIMENSIONS
            vec[0] = float(idx)
            vectors.append(vec)
        return vectors


class FakeCopy:
    def __init__(self, stage):
        self.stage = stage

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def write_row(self, row):
        self.stage.append(row)


class FakeCursor:
    def __init__(self, db):
        self.db = db
        self._result = []

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False

    def copy(self, sql):
        return FakeCopy(self.db.stage)

    def execute(self, sql, params=None):
        if "TRUNCATE product_upsert_stage" in sql:
            self.db.stage.clear()
            self._result = []
        elif "INSERT INTO master_barang" in sql:
            latest_by_asin = {}
            for row in self.db.stage:
                latest_by_asin[row[0]] = row
            results = []
            for asin, row in latest_by_asin.items():
                is_new = asin not in self.db.products
                self.db.products[asin] = {
                    "asin": row[0],
                    "title": row[1],
                    "category": row[2],
                    "description": row[3],
                    "price": row[4],
                    "embedding": row[5],
                }
                results.append((is_new,))
            self._result = results
        elif "SELECT embedding_version FROM catalog_state" in sql:
            self._result = [(self.db.embedding_version,)] if self.db.embedding_version else []
        else:
            self._result = []
        return self

    def fetchone(self):
        return self._result[0] if self._result else None

    def fetchall(self):
        return list(self._result)


class FakeDB:
    def __init__(self, embedding_version=VERSION):
        self.embedding_version = embedding_version
        self.stage = []
        self.products = {}

    def transaction(self):
        return nullcontext()

    def cursor(self):
        return FakeCursor(self)

    def execute(self, sql, params=None):
        return FakeCursor(self).execute(sql, params)


class StoreTests(unittest.TestCase):
    def test_prepare_product_matches_metadata_format(self):
        row = {
            "parent_asin": "b00abcdefg",
            "title": " USB-C\x00 hub ",
            "features": ["Dual\nHDMI", None],
            "description": ["For travel"],
            "price": "$1,234.50",
        }
        prepared = prepare_product(row, default_category="Electronics")
        expected = metadata_product(row, "Electronics")
        self.assertEqual(
            (
                prepared.asin,
                prepared.title,
                prepared.category,
                prepared.description,
                prepared.price,
                prepared.embedding_text,
            ),
            expected,
        )

    def test_prepare_product_validation_errors(self):
        with self.assertRaises(ValueError):
            prepare_product({"asin": "SHORT", "title": "Mouse", "category": "Electronics"})
        with self.assertRaises(ValueError):
            prepare_product({"asin": "B00ABCDEFG", "title": "   ", "category": "Electronics"})
        with self.assertRaises(ValueError):
            prepare_product({"asin": "B00ABCDEFG", "title": "Mouse", "category": "Invalid Category!"})
        with self.assertRaises(ValueError):
            prepare_product({"asin": "B00ABCDEFG", "title": "Mouse", "category": "Electronics", "price": "-5"})

    def test_vector_literal_validation(self):
        good = [0.0] * DIMENSIONS
        good[0] = 0.5
        self.assertTrue(vector_literal(good).startswith("[0.5,0,"))
        with self.assertRaises(ValueError):
            vector_literal([0.1, 0.2])
        with self.assertRaises(ValueError):
            vector_literal([0.0] * DIMENSIONS)
        bad = [0.0] * DIMENSIONS
        bad[0] = float("nan")
        with self.assertRaises(ValueError):
            vector_literal(bad)

    def test_load_products_json_jsonl_and_csv(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)

            json_path = root / "items.json"
            json_path.write_text(json.dumps([{"asin": "B000000001", "title": "Cable"}]), encoding="utf-8")
            self.assertEqual(load_products(json_path), [{"asin": "B000000001", "title": "Cable"}])

            jsonl_path = root / "items.jsonl"
            jsonl_path.write_text(
                '{"asin": "B000000001", "title": "Cable"}\n\n{"asin": "B000000002", "title": "Dock"}\n',
                encoding="utf-8",
            )
            self.assertEqual(len(load_products(jsonl_path)), 2)

            csv_path = root / "items.csv"
            csv_path.write_text("asin,title,category,price\nB000000003,Mouse,Electronics,29.99\n", encoding="utf-8")
            self.assertEqual(
                load_products(csv_path),
                [{"asin": "B000000003", "title": "Mouse", "category": "Electronics", "price": "29.99"}],
            )

            with self.assertRaises(ValueError):
                load_products(root / "items.txt")

    def test_save_products_insert_update_dedup_and_skip_invalid(self):
        db = FakeDB()
        encoder = FakeEncoder()

        first = save_products(
            db,
            [
                {"asin": "B000000001", "title": "Old Title", "category": "Electronics", "price": "10.00"},
                {"asin": "B000000001", "title": "New Title", "category": "Electronics", "price": "12.50"},
                {"asin": "INVALID", "title": "Broken", "category": "Electronics"},
                {"asin": "B000000002", "title": "Kettle", "price": "25"},
            ],
            encoder=encoder,
            default_category="Home_and_Kitchen",
            batch_size=10,
            skip_invalid=True,
        )
        self.assertEqual(first, SaveResult(processed=3, inserted=2, updated=0, skipped=1))
        self.assertEqual(db.products["B000000001"]["title"], "New Title")
        self.assertEqual(db.products["B000000001"]["price"], Decimal("12.50"))
        self.assertEqual(db.products["B000000002"]["category"], "Home_and_Kitchen")
        # Duplicate ASIN inside the batch should only be encoded once with its latest value.
        self.assertEqual(len(encoder.calls[0]), 2)

        second = save_products(
            db,
            [
                {"asin": "B000000001", "title": "Updated Again", "category": "Electronics", "price": "15.00"},
                {"asin": "B000000003", "title": "Lamp", "category": "Home_and_Kitchen", "price": ""},
            ],
            encoder=encoder,
        )
        self.assertEqual(second, SaveResult(processed=2, inserted=1, updated=1, skipped=0))
        self.assertEqual(db.products["B000000001"]["title"], "Updated Again")
        self.assertIsNone(db.products["B000000003"]["price"])

    def test_save_products_rejects_embedding_version_mismatch(self):
        db = FakeDB(embedding_version="different-model:v0")
        with self.assertRaises(RuntimeError):
            save_products(
                db,
                [{"asin": "B000000001", "title": "Mouse", "category": "Electronics"}],
                encoder=FakeEncoder(),
            )

    def test_upsert_products_rejects_mismatched_lengths(self):
        db = FakeDB()
        record = prepare_product({"asin": "B000000001", "title": "Mouse", "category": "Electronics"})
        with self.assertRaises(ValueError):
            upsert_products(db, [record], [])


if __name__ == "__main__":
    unittest.main()
