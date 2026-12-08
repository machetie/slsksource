#!/usr/bin/env python3
"""A fake Ether for the pairing tests: python3 fake_ether.py PORT GOOD_CODE.

POST /ether/plugins/pair   {"code": GOOD_CODE} -> {"credential": "fake-credential"}, else 401
GET  /ether/plugins/tunnel WebSocket, needs header X-Ether-Plugin-Credential: fake-credential;
                           answers the hello with a welcome frame and then stays open.
Standard library only. Not Ether: it checks nothing else.
"""
import base64
import hashlib
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
GOOD = sys.argv[2]
CRED = "fake-credential"
GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


def read_exact(rfile, n):
    buf = b""
    while len(buf) < n:
        chunk = rfile.read(n - len(buf))
        if not chunk:
            raise EOFError
        buf += chunk
    return buf


def read_frame(rfile):
    b1, b2 = read_exact(rfile, 2)
    n = b2 & 0x7F
    if n == 126:
        n = int.from_bytes(read_exact(rfile, 2), "big")
    elif n == 127:
        n = int.from_bytes(read_exact(rfile, 8), "big")
    mask = read_exact(rfile, 4) if b2 & 0x80 else b""
    data = read_exact(rfile, n)
    if mask:
        data = bytes(c ^ mask[i % 4] for i, c in enumerate(data))
    return b1 & 0x0F, data


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        sys.stderr.write("fake-ether: " + fmt % args + "\n")

    def reply(self, code, body=b"{}"):
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        try:
            code = json.loads(self.rfile.read(n) or b"{}").get("code")
        except ValueError:
            code = None
        if self.path == "/ether/plugins/pair" and code == GOOD:
            self.reply(200, json.dumps({"credential": CRED}).encode())
        else:
            self.reply(401)

    def do_GET(self):
        if self.path != "/ether/plugins/tunnel" or self.headers.get("X-Ether-Plugin-Credential") != CRED:
            self.reply(401)
            return
        key = self.headers.get("Sec-WebSocket-Key", "")
        accept = base64.b64encode(hashlib.sha1((key + GUID).encode()).digest()).decode()
        self.send_response(101)
        self.send_header("Upgrade", "websocket")
        self.send_header("Connection", "Upgrade")
        self.send_header("Sec-WebSocket-Accept", accept)
        self.send_header("Sec-WebSocket-Protocol", "ether-tunnel-v1")
        self.end_headers()
        self.wfile.flush()
        try:
            read_frame(self.rfile)  # the hello
            welcome = json.dumps({"type": "welcome"}).encode()
            self.wfile.write(bytes([0x81, len(welcome)]) + welcome)
            self.wfile.flush()
            while True:
                op, _ = read_frame(self.rfile)
                if op == 8:
                    break
        except (EOFError, OSError):
            pass
        self.close_connection = True


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
