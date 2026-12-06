#!/usr/bin/env python3
"""A tiny fake slskd for the setup-script CI job: GET /api/v0/application only.
Answers 200 with a logged-in server when the X-API-Key header matches, else 401."""
import json
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

KEY = sys.argv[2]
PORT = int(sys.argv[1])


class H(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.headers.get("X-API-Key") != KEY:
            self.send_response(401)
            self.end_headers()
            return
        body = json.dumps({"server": {"state": "Connected, LoggedIn", "isLoggedIn": True}}).encode()
        self.send_response(200 if self.path.startswith("/api/v0/application") else 404)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


HTTPServer(("127.0.0.1", PORT), H).serve_forever()
