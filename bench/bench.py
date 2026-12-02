"""Compare ANN against full-precision neighbors, then run a closed-loop load test."""
import argparse
import json
import math
import time
from concurrent.futures import ThreadPoolExecutor
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import urlopen

DEFAULT_QUERIES = [
    {"q": "wireless noise cancelling headphones for commuting"},
    {"q": "USB C docking station with dual monitors", "category": "Electronics", "max_price": 150},
    {"q": "portable power bank for travel", "category": "Electronics"},
    {"q": "airtight glass containers for meal prep", "category": "Home_and_Kitchen"},
    {"q": "waterproof hiking jacket", "category": "Clothing_Shoes_and_Jewelry", "max_price": 100},
    {"q": "compact cordless vacuum for a small apartment", "category": "Home_and_Kitchen"},
]


def request(url, path, timeout):
    with urlopen(url.rstrip("/") + path, timeout=timeout) as response:
        return json.load(response)


def search(url, query, mode, args):
    params = dict(query, mode=mode, limit=args.k, candidates=args.candidates, ef_search=args.ef)
    return request(url, "/v1/search?" + urlencode(params), args.timeout)


def run_recall(queries, args):
    scores = []
    for query in queries:
        exact = search(args.url, query, "exact", args)
        ann = search(args.url, query, "ann", args)
        exact_ids = {item["asin"] for item in exact["items"]}
        ann_ids = {item["asin"] for item in ann["items"]}
        recall = len(exact_ids & ann_ids) / len(exact_ids) if exact_ids else None
        if recall is not None:
            scores.append(recall)
        print(json.dumps({
            **query, "recall_at_k": recall, "exact_returned": len(exact_ids), "ann_returned": len(ann_ids),
            "exact_db_ms": exact["timing_ms"]["search_db"], "ann_db_ms": ann["timing_ms"]["search_db"],
        }))
    if not scores:
        raise SystemExit("No eligible exact results. Seed the requested categories or supply --queries.")
    print(json.dumps({"mean_recall_at_k": sum(scores) / len(scores), "queries_with_matches": len(scores)}))


def percentiles(samples):
    if not samples:
        return {}
    ordered = sorted(samples)
    return {
        f"p{percentile}": round(ordered[math.ceil(len(ordered) * percentile / 100) - 1], 3)
        for percentile in (50, 95, 99)
    }


def run_load(queries, args):
    def one(index):
        start = time.perf_counter()
        try:
            body = search(args.url, queries[index % len(queries)], args.mode, args)
            error = None
        except HTTPError as exc:
            error = str(exc.code)
            exc.close()
        except (OSError, URLError, ValueError) as exc:
            error = type(exc).__name__
        elapsed = (time.perf_counter() - start) * 1000
        return error, elapsed, body["timing_ms"] if error is None else {}

    if args.warmup:
        for index in range(args.warmup):
            error, _, _ = one(index)
            if error:
                raise SystemExit(f"Warm-up failed with {error}; inspect the services or use --warmup 0")
    wall_start = time.perf_counter()
    with ThreadPoolExecutor(max_workers=args.concurrency) as pool:
        samples = list(pool.map(one, range(args.requests)))
    elapsed = time.perf_counter() - wall_start
    errors = {}
    latency, embedding, database = [], [], []
    for error, ms, stages in samples:
        if error:
            errors[error] = errors.get(error, 0) + 1
        else:
            latency.append(ms)
            embedding.append(stages["embedding"])
            database.append(stages["search_db"])
    print(json.dumps({
        "mode": args.mode, "ef_search": args.ef, "candidates": args.candidates,
        "concurrency": args.concurrency, "requests": args.requests, "success": len(latency), "errors": errors,
        "attempted_rps": round(args.requests / elapsed, 2), "successful_rps": round(len(latency) / elapsed, 2),
        "successful_latency_ms": percentiles(latency), "embedding_ms": percentiles(embedding),
        "search_db_ms": percentiles(database),
    }, indent=2))
    if not latency:
        raise SystemExit("All measured requests failed")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", default="http://127.0.0.1:8080")
    parser.add_argument("--queries", help="JSON array of {q, category?, min_price?, max_price?}")
    parser.add_argument("--mode", choices=("ann", "hybrid", "lexical"), default="hybrid")
    parser.add_argument("--k", type=int, default=10)
    parser.add_argument("--candidates", type=int, default=100)
    parser.add_argument("--ef", type=int, default=100)
    parser.add_argument("--requests", type=int, default=120)
    parser.add_argument("--warmup", type=int, default=12)
    parser.add_argument("--concurrency", type=int, default=2)
    parser.add_argument("--timeout", type=float, default=40)
    parser.add_argument("--skip-recall", action="store_true")
    parser.add_argument("--recall-only", action="store_true")
    args = parser.parse_args()
    if not (1 <= args.k <= 50 and args.k <= args.candidates <= 250 and 1 <= args.ef <= 1000):
        parser.error("invalid k, candidates or ef")
    if min(args.requests, args.concurrency, args.timeout) <= 0 or args.warmup < 0 or (args.skip_recall and args.recall_only):
        parser.error("invalid workload settings")
    if args.queries:
        with open(args.queries, encoding="utf-8") as source:
            queries = json.load(source)
    else:
        queries = DEFAULT_QUERIES
    if not isinstance(queries, list) or not queries or any(not isinstance(q, dict) or not q.get("q") for q in queries):
        parser.error("queries must be a non-empty array of objects containing q")
    request(args.url, "/readyz", 5)
    if not args.skip_recall:
        run_recall(queries, args)
    if not args.recall_only:
        run_load(queries, args)


if __name__ == "__main__":
    main()
