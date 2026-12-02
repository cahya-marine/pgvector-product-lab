import re
from decimal import Decimal, InvalidOperation, ROUND_HALF_UP

ASIN = re.compile(r"[A-Z0-9]{10}")
COLUMNS = ["parent_asin", "title", "description", "features", "price"]


def clean(value):
    return " ".join(value.replace("\x00", " ").split()) if isinstance(value, str) else ""


def price_value(value):
    try:
        amount = Decimal(str(value).strip().removeprefix("$").replace(",", ""))
        if amount.is_finite() and 0 <= amount <= Decimal("9999999999.99"):
            return amount.quantize(Decimal("0.01"), rounding=ROUND_HALF_UP)
    except InvalidOperation:
        pass
    return None


def product(row, category):
    asin = clean(row["parent_asin"]).upper()
    title = clean(row["title"])[:500]
    if not ASIN.fullmatch(asin) or not title:
        return None
    parts = []
    for field in ("features", "description"):
        items = row[field]
        if isinstance(items, str):
            items = [items]
        for item in items or []:
            if text := clean(item):
                parts.append(text)
    description = " ".join(parts)[:1500]
    text = f"{title}. {category.replace('_', ' ')}. {description[:320]}"
    return asin, title, category, description, price_value(row["price"]), text


def parquet_batches(file, offset, batch_size):
    start = 0
    for index in range(file.num_row_groups):
        end = start + file.metadata.row_group(index).num_rows
        if end > offset:
            for batch in file.iter_batches(batch_size=batch_size, row_groups=[index], columns=COLUMNS):
                cut = max(0, offset - start)
                start += batch.num_rows
                if cut < batch.num_rows:
                    yield batch.slice(cut)
        start = end
