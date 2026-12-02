"""Exercise the running API against the imported catalog."""
import argparse
import json
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

from bench import request


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", default="http://127.0.0.1:8080")
    args = parser.parse_args()

    def get(path):
        return request(args.url, path, timeout=40)

    def search(**query):
        return get("/v1/search?" + urlencode(query))

    require(get("/healthz")["status"] == "ok", "health check failed")
    require(get("/readyz")["status"] == "ready", "readiness check failed")
    base = search(q="wireless headphones", mode="ann", limit=3)
    require(len(base["items"]) > 0, "ANN returned no products")
    example = base["items"][0]
    asin, category = example["asin"], example["category"]
    require(get("/v1/products/" + asin)["asin"] == asin, "product lookup failed")
    lexical = search(q=asin, mode="lexical")["items"]
    require(any(item["asin"] == asin for item in lexical), "lexical lookup did not find a known ASIN")
    payload = {"window": 10, "rules": [{"category": category, "points": 5}]}
    ranked_request = Request(args.url.rstrip("/") + "/v1/search/rank?" + urlencode({"q": asin, "mode": "lexical"}),
                             data=json.dumps(payload).encode(), headers={"Content-Type": "application/json"})
    with urlopen(ranked_request, timeout=40) as response:
        ranked = json.load(response)
    known = next((row for row in ranked["items"] if row["asin"] == asin), None)
    require(known and known["matched_rules"] == [1] and known["final_points"] == known["base_points"] + 5,
            "conditional ranking failed on a stored product")
    for mode in ("ann", "exact", "hybrid"):
        data = search(q="wireless headphones", mode=mode, category=category, limit=3)
        require(data["mode"] == mode and data["items"], f"{mode} returned no filtered products")
        require(all(item["category"] == category for item in data["items"]), f"{mode} category filter failed")
    if example["price_usd"] is not None:
        data = search(q=asin, mode="lexical", min_price=example["price_usd"], max_price=example["price_usd"])
        require(any(item["asin"] == asin for item in data["items"]), "inclusive price bounds excluded the product")
        require(all(item["price_usd"] == example["price_usd"] for item in data["items"]), "price bounds failed")
    try:
        search(q="headphones", min_price=20, max_price=10)
    except HTTPError as exc:
        require(exc.code == 400, f"invalid request returned HTTP {exc.code}")
        exc.close()
    else:
        raise SystemExit("invalid request was accepted")
    query = {"q": "wireless headphones", "mode": "ann", "limit": 3}
    for analyze in (0, 1):
        report = get("/v1/search/explain?" + urlencode(dict(query, analyze=analyze)))
        require(report["analyzed"] == bool(analyze), "diagnostic mode mismatch")
        require("$" in report["sql_template"], "diagnostic SQL was not parameterized")
        plan = report["explain"]["Plan"]
        require(bool(plan["Node Type"]), "diagnostic plan is empty")
        require(("Actual Rows" in plan) == bool(analyze), "diagnostic actual rows mismatch")
    for mode, text in (("lexical", asin), ("ann", "wireless headphones")):
        trace_query = urlencode({"q": text, "mode": mode, "limit": 3})
        with urlopen(args.url.rstrip("/") + "/v1/search/trace?" + trace_query, timeout=40) as response:
            require(response.headers.get_content_type() == "application/x-ndjson", "wrong trace content type")
            events = [json.loads(line) for line in response if line.strip()]
        expected = [("api", "started"), ("api", "completed")]
        expected += [("embed", "skipped")] if mode == "lexical" else [("embed", "started"), ("embed", "completed")]
        expected += [("retrieve", "started"), ("retrieve", "completed"), ("rank", "completed")]
        require([(event["stage"], event["state"]) for event in events] == expected, "unexpected trace stages")
        if mode == "ann":
            embedding = events[3]["data"]
            require(embedding["dimensions"] == 384 and len(embedding["first_values"]) == 8, "wrong embedding trace")
        result = events[-1]["data"]["items"]
        require(bool(result), "trace did not return catalog rows")
        stored = get("/v1/products/" + result[0]["asin"])
        require(result[0]["description"] == stored["description"], "trace description differs from stored product")
    print(f"Smoke passed for search, lookup, request validation, query plans and live trace (ASIN {asin}).")


if __name__ == "__main__":
    main()
