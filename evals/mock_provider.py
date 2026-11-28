import json, os, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(os.environ.get("PORT", "18081"))
REJECT_SCHEMA = os.environ.get("REJECT_SCHEMA") == "1"
REJECT_JSON_OBJECT = os.environ.get("REJECT_JSON_OBJECT") == "1"
REJECT_THINKING = os.environ.get("REJECT_THINKING") == "1"
REJECT_STREAM_OPTIONS = os.environ.get("REJECT_STREAM_OPTIONS") == "1"
REQUIRE_KEY = os.environ.get("REQUIRE_KEY", "test-key")

REVIEW = {
    "areas_reviewed": ["retry classification", "test adequacy"],
    "findings": [{
        "id": "F1",
        "severity": "major",
        "confidence": "high",
        "location": "src/main/java/com/example/logging/network/LogUploadClient.kt:60",
        "claim": "The upload client does not classify 4xx as permanent, so a permanent rejection is retried forever.",
        "evidence": "LogUploadClient.kt maps every non-2xx to the same transient UploadResult.",
    }],
}

class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(n)
        try: body = json.loads(raw)
        except Exception:
            return self.err(400, "bad json")
        if self.headers.get("Authorization") != "Bearer " + REQUIRE_KEY:
            return self.err(401, "missing or bad bearer token")
        if REJECT_THINKING and "chat_template_kwargs" in body:
            return self.err(400, "unsupported chat_template_kwargs")
        if REJECT_STREAM_OPTIONS and "stream_options" in body:
            return self.err(400, "unsupported stream_options")
        rf = body.get("response_format") or {}
        if REJECT_SCHEMA and rf.get("type") == "json_schema":
            return self.err(400, "unsupported response_format json_schema")
        if REJECT_JSON_OBJECT and rf.get("type") == "json_object":
            return self.err(400, "unsupported response_format json_object")
        msgs = body.get("messages") or []
        sysmsg = " ".join(m.get("content", "") for m in msgs if m.get("role") == "system").lower()
        if "detection pass" in sysmsg or "adjudication pass" in sysmsg:
            content = json.dumps(REVIEW)
        else:
            content = json.dumps({"areas_reviewed": ["smoke"], "findings": []})
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        chunks = [
            {"choices": [{"delta": {"content": content}}]},
            {"choices": [{"delta": {}, "finish_reason": "stop"}], "usage": {"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}},
        ]
        for c in chunks:
            self.wfile.write(("data: " + json.dumps(c) + "\n\n").encode())
            self.wfile.flush()
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()
    def err(self, code, msg):
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps({"error": {"message": msg}}).encode())

ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
