#!/usr/bin/env python3
"""A tiny fake slskd for the setup-script CI job: GET /api/v0/application and /api/v0/server.
Answers 200 with a logged-in server when the X-API-Key header matches, else 401.
Usage: fake_slskd.py PORT KEY [BIND_ADDRESS]   (default bind address 127.0.0.1)"""
import json
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer

KEY = sys.argv[2]
PORT = int(sys.argv[1])
BIND = sys.argv[3] if len(sys.argv) > 3 else "127.0.0.1"


class H(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.headers.get("X-API-Key") != KEY:
            self.send_response(401)
            self.end_headers()
            return
        body = json.dumps({"server": {"state": "Connected, LoggedIn", "isLoggedIn": True}}).encode()
        ok = self.path.startswith(("/api/v0/application", "/api/v0/server"))
        self.send_response(200 if ok else 404)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass


HTTPServer((BIND, PORT), H).serve_forever()
