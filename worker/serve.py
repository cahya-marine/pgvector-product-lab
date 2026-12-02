import json
import logging
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import BoundedSemaphore

from model import DIMENSIONS, VERSION, Encoder

logging.basicConfig(level=logging.INFO)


def main():
    encoder = Encoder()
    encoder.encode(["embedding readiness check"])
    slots = BoundedSemaphore(int(os.getenv("EMBED_CONCURRENCY", "2")))

    class Handler(BaseHTTPRequestHandler):
        def setup(self):
            super().setup()
            self.connection.settimeout(5)

        def log_message(self, *_):
            pass

        def reply(self, status, payload):
            body = json.dumps(payload, allow_nan=False).encode()
            try:
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            except (BrokenPipeError, ConnectionResetError, TimeoutError):
                pass

        def do_GET(self):
            if self.path == "/readyz":
                self.reply(200, {"version": VERSION, "dimensions": DIMENSIONS})
            else:
                self.reply(404, {"error": "not_found"})

        def do_POST(self):
            if self.path not in ("/embed", "/embed/document"):
                self.reply(404, {"error": "not_found"})
                return
            is_document = self.path == "/embed/document"
            try:
                length = int(self.headers.get("Content-Length", "0"))
                if not 1 <= length <= (16384 if is_document else 4096):
                    raise ValueError
                data = json.loads(self.rfile.read(length))
                query = data.get("text") if isinstance(data, dict) else None
                if not isinstance(query, str) or not query.strip() or len(query) > (1024 if is_document else 256):
                    raise ValueError
            except (ValueError, TimeoutError):
                self.reply(400, {"error": "invalid_query"})
                return
            if not slots.acquire(blocking=False):
                self.reply(503, {"error": "embedding_busy"})
                return
            try:
                vector = encoder.encode([query])[0].tolist()
                self.reply(200, {"version": VERSION, "vector": vector})
            except Exception:
                logging.exception("embedding failed")
                self.reply(500, {"error": "embedding_failed"})
            finally:
                slots.release()

    logging.info("encoder ready version=%s", VERSION)
    ThreadingHTTPServer(("0.0.0.0", 8090), Handler).serve_forever()


if __name__ == "__main__":
    main()
