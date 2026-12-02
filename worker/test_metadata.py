import tempfile
import unittest
from decimal import Decimal
from pathlib import Path

import pyarrow as pa
import pyarrow.parquet as pq

from metadata import parquet_batches, price_value, product


class MetadataTests(unittest.TestCase):
    def test_cleanup_and_prices(self):
        row = {
            "parent_asin": "b00abcdefg",
            "title": " USB-C\x00 hub ",
            "features": ["Dual\nHDMI", None],
            "description": ["For travel"],
            "price": "$1,234.50",
        }
        self.assertEqual(
            product(row, "Electronics"),
            ("B00ABCDEFG", "USB-C hub", "Electronics", "Dual HDMI For travel",
             Decimal("1234.50"), "USB-C hub. Electronics. Dual HDMI For travel"),
        )
        for value in (None, "not available", "NaN", "-1", "10000000000"):
            self.assertIsNone(price_value(value))
        self.assertIsNone(product(dict(row, title=" "), "Electronics"))

    def test_resume_mid_batch_and_skip_row_groups(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "sample.parquet"
            count = 19
            pq.write_table(pa.table({
                "parent_asin": list(range(count)),
                "title": ["product"] * count,
                "description": [""] * count,
                "features": [""] * count,
                "price": [1] * count,
            }), path, row_group_size=5)
            with pq.ParquetFile(path) as source:
                for offset in (0, 2, 4, 5, 9, 18, 19):
                    values = [
                        value for batch in parquet_batches(source, offset, 3)
                        for value in batch.column("parent_asin").to_pylist()
                    ]
                    self.assertEqual(values, list(range(offset, count)))


if __name__ == "__main__":
    unittest.main()
