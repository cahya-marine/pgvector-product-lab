"""Download the public Wilhelmsen product catalogue into a resumable dataset.

Uses standard-library modules only; database ingestion uses catalog.py upsert.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import csv
from datetime import datetime, timezone
import hashlib
from html.parser import HTMLParser
import json
from pathlib import Path
import re
import time
from urllib.request import Request, urlopen
import xml.etree.ElementTree as ET

ROOT = "https://www.wilhelmsen.com"


class TextParser(HTMLParser):
    def __init__(self):
        super().__init__()
        self.lines = []
        self.hidden = 0
        self.in_h1 = False
        self.title = []

    def handle_starttag(self, tag, attrs):
        if tag in ("script", "style"):
            self.hidden += 1
        if tag == "h1":
            self.in_h1 = True

    def handle_endtag(self, tag):
        if tag in ("script", "style"):
            self.hidden = max(0, self.hidden - 1)
        if tag == "h1":
            self.in_h1 = False

    def handle_data(self, data):
        text = " ".join(data.split())
        if text and not self.hidden:
            self.lines.append(text)
            if self.in_h1:
                self.title.append(text)


def parse_product(html, url):
    parser = TextParser()
    parser.feed(html)
    text = "\n".join(parser.lines)
    # Family pages also contain Product number labels on bundle cards.
    # Only the main product header identifies the current page's SKU.
    header = text.split("\nProduct information\n", 1)[0]
    match = re.search(r"Product number:\s*(\d{6})\b", header)
    if not match:
        return None  # Category pages and product families without a SKU.
    sku = match.group(1)
    title = " ".join(parser.title)
    if not title:
        raise ValueError("product number found without title")
    body = text[match.end():]
    # Related products must never become attributes of the current item.
    # The first occurrence may be the navigation tabs; use the final section
    # headings by starting after the last Product information heading.
    info = body.rfind("\nProduct information\n")
    intro = body.split("\nProduct information\n", 1)[0].strip()
    detail = body[info + len("\nProduct information\n"):] if info >= 0 else body
    ends = [detail.find(marker) for marker in ("\nRelated products\n", "\nDocuments\n", "\nDirections for use\n", "\nPrint\n")]
    detail = detail[:min((i for i in ends if i >= 0), default=len(detail))]
    category = url.split("/products/", 1)[1].split("/", 1)[0].replace("-", "_").title()
    updated = re.search(r"Last updated:\s*([^\n]+)", text)
    return {
        "asin": "WSS0" + sku,  # Technical 10-character ID, NOT an Amazon ASIN.
        "sku": "WSS-" + sku,
        "source_sku": sku,
        "title": title,
        "category": "Marine_" + category,
        "description": (f"Wilhelmsen product number {sku}. " + intro + "\n" + detail).strip(),
        "price": None,
        "source": "Wilhelmsen",
        "source_url": url,
        "source_updated_at": updated.group(1) if updated else None,
    }


def fetch(url):
    for attempt in range(4):
        try:
            req = Request(url, headers={"User-Agent": "MarineCatalogueLab/1.0 (local research dataset)"})
            with urlopen(req, timeout=45) as response:
                return response.read().decode("utf-8-sig")
        except Exception:
            if attempt == 3:
                raise
            time.sleep(2 ** attempt)


def collect(output, workers=4, limit=None):
    output = Path(output)
    output.mkdir(parents=True, exist_ok=True)
    cache = output / "cache"
    cache.mkdir(exist_ok=True)
    robots = fetch(ROOT + "/robots.txt")
    from urllib.robotparser import RobotFileParser
    policy = RobotFileParser()
    policy.parse(robots.splitlines())
    sitemap = fetch(ROOT + "/sitemap.xml")
    (output / "sitemap.xml").write_text(sitemap, encoding="utf-8")
    urls = sorted({node.text for node in ET.fromstring(sitemap).iter()
                   if node.tag.endswith("}loc") and node.text
                   and node.text.startswith(ROOT + "/product-catalogue/products/")})
    if not urls:
        raise RuntimeError("sitemap contained no product URLs")
    if limit:
        urls = urls[:limit]
    print(f"Discovered {len(urls)} product URLs", flush=True)

    def get(url):
        if not policy.can_fetch("MarineCatalogueLab", url):
            return url, None, "robots.txt disallows URL"
        path = cache / (hashlib.sha256(url.encode()).hexdigest() + ".html")
        try:
            if not path.exists():
                html = fetch(url)
                tmp = path.with_suffix(".tmp")
                tmp.write_text(html, encoding="utf-8")
                tmp.replace(path)
                time.sleep(0.25)
            return url, parse_product(path.read_text(encoding="utf-8"), url), None
        except Exception as exc:
            return url, None, str(exc)

    products, failures, skipped = {}, [], []
    with ThreadPoolExecutor(max_workers=workers) as pool:
        for i, (url, row, error) in enumerate(pool.map(get, urls), 1):
            if error:
                failures.append({"url": url, "error": error})
            elif row:
                products.setdefault(row["source_sku"], row)
            else:
                skipped.append(url)
            if i % 100 == 0 or i == len(urls):
                print(f"Pages {i}/{len(urls)}; unique SKUs {len(products)}; errors {len(failures)}", flush=True)
    rows = sorted(products.values(), key=lambda x: x["source_sku"])
    target = output / "products.jsonl"
    temporary = target.with_suffix(".tmp")
    temporary.write_text("".join(json.dumps(row, ensure_ascii=False) + "\n" for row in rows), encoding="utf-8")
    temporary.replace(target)
    if rows:
        with (output / "products.csv").open("w", encoding="utf-8", newline="") as handle:
            writer = csv.DictWriter(handle, fieldnames=list(rows[0]))
            writer.writeheader()
            writer.writerows(rows)
    manifest = {"source": ROOT + "/product-catalogue/", "retrieved_at": datetime.now(timezone.utc).isoformat(),
                "discovered_urls": len(urls), "unique_skus": len(rows), "failures": failures,
                "pages_without_sku": skipped, "complete": not failures,
                "id_mapping": "asin is WSS0 + six-digit supplier product number, not an Amazon ASIN",
                "price": "null: source does not supply a public price",
                "scope": "Wilhelmsen product URLs in sitemap; not the full IMPA catalogue"}
    (output / "manifest.json").write_text(json.dumps(manifest, indent=2), encoding="utf-8")
    if failures:
        raise RuntimeError(f"{len(failures)} pages failed; rerun to retry using cached successes")
    if not rows:
        raise RuntimeError("no products extracted")
    return manifest


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", default="data/marine")
    parser.add_argument("--workers", type=int, choices=range(1, 9), default=4)
    parser.add_argument("--limit", type=int, help="Optional small smoke collection")
    args = parser.parse_args()
    collect(args.output, args.workers, args.limit)
