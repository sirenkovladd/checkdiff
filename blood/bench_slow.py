#!/usr/bin/env python3
"""Measure startup-to-ready and API latency while 8 slow (200 ms) sources check.

Run after building bin/checkdiff (Go) and /tmp/checkdiff-blood-release or
with arguments: python3 blood/bench_slow.py <go-binary> <blood-binary>.
"""
import http.client, json, pathlib, signal, socket, statistics, subprocess, sys, tempfile, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

class QuietThreadingHTTPServer(ThreadingHTTPServer):
    daemon_threads = True
    def handle_error(self, request, client_address):
        pass

ROOT = pathlib.Path(__file__).resolve().parent.parent
TOKEN = "bench-token"

class SlowHandler(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass
    def do_GET(self):
        time.sleep(0.2)
        body = json.dumps({"data": [{"id": "a", "name": "A"}, {"id": "b", "name": "B"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

def config(port, upstream_port):
    head = f'''[ntfy]
server = "http://127.0.0.1:{upstream_port}/ntfy"
topic = "t"

[web]
listen = "127.0.0.1:{port}"
token = "{TOKEN}"

[check]
check_interval = "15s"
'''
    for i in range(8):
        head += f'''[[sources]]
id = "s{i}"
name = "S{i}"
type = "json"
url = "http://127.0.0.1:{upstream_port}/data.json"
items_path = "data"
id_field = "id"
title_field = "name"
check_interval = "15s"
enabled = true
'''
    return head

def api(port, path, timeout=5):
    c = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    t = time.perf_counter()
    c.request("GET", path, headers={"Authorization": f"Bearer {TOKEN}"})
    r = c.getresponse()
    b = r.read()
    c.close()
    return r.status, time.perf_counter() - t, b

def warmup(binary, port, cfg, state):
    if state.exists():
        state.unlink()
    proc = subprocess.Popen([str(binary), "-config", str(cfg), "-state", str(state)],
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        deadline = time.time() + 6
        while time.time() < deadline:
            try:
                st, _, _ = api(port, "/api/state", timeout=1)
                if st == 200:
                    break
            except Exception:
                pass
            time.sleep(0.005)
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except Exception:
            proc.kill(); proc.wait()
    if state.exists():
        state.unlink()

def measure(binary, port, name, upstream_port, tmp):
    cfg = tmp / f"{name}.toml"
    cfg.write_text(config(port, upstream_port))
    state = tmp / f"{name}-state.json"
    if state.exists():
        state.unlink()
    warmup(binary, port, cfg, state)
    proc = subprocess.Popen([str(binary), "-config", str(cfg), "-state", str(state)],
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    t0 = time.perf_counter()
    ready = None
    max_api = 0.0
    stalls = 0
    stop = False
    def poller():
        nonlocal max_api, stalls
        while not stop:
            try:
                _, dt, _ = api(port, "/api/overview", timeout=2)
                max_api = max(max_api, dt * 1000)
                if dt > 0.1:
                    stalls += 1
            except Exception:
                pass
            time.sleep(0.02)
    th = threading.Thread(target=poller, daemon=True)
    th.start()
    deadline = time.time() + 15
    while time.time() < deadline:
        try:
            st, _, b = api(port, "/api/state", timeout=1)
            if st == 200:
                d = json.loads(b)
                if len(d) == 8 and all(v.get("items_count", 0) >= 1 for v in d.values()):
                    ready = time.perf_counter() - t0
                    break
        except Exception:
            pass
        time.sleep(0.003)
    stop = True
    th.join(timeout=1)
    proc.send_signal(signal.SIGTERM)
    try:
        proc.wait(timeout=3)
    except Exception:
        proc.kill(); proc.wait()
    return {"ready_ms": round(ready * 1000, 1) if ready else None,
            "max_api_ms": round(max_api, 1), "stalls_gt_100ms": stalls}

def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def summarize(rows):
    return {
        "ready_ms": round(statistics.median(r["ready_ms"] for r in rows), 1),
        "max_api_ms": round(statistics.median(r["max_api_ms"] for r in rows), 1),
        "stalls_gt_100ms": sum(r["stalls_gt_100ms"] for r in rows),
    }


def main():
    go_bin = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else ROOT / "bin" / "checkdiff")
    blood_bin = pathlib.Path(sys.argv[2] if len(sys.argv) > 2 else "/tmp/checkdiff-blood-release")
    trials = int(sys.argv[3]) if len(sys.argv) > 3 else 3
    up = QuietThreadingHTTPServer(("127.0.0.1", 0), SlowHandler)
    port = up.server_address[1]
    threading.Thread(target=up.serve_forever, daemon=True).start()
    tmp = pathlib.Path(tempfile.mkdtemp(prefix="checkdiff-slow-"))
    try:
        rows = {"go": [], "blood": []}
        binaries = {"go": go_bin, "blood": blood_bin}
        for i in range(trials):
            order = ["go", "blood"] if i % 2 == 0 else ["blood", "go"]
            for label in order:
                rows[label].append(measure(binaries[label], free_port(), label, port, tmp))
        res = {label: summarize(rows[label]) for label in ("go", "blood")}
        print(json.dumps(res, indent=2))
    finally:
        up.shutdown()

if __name__ == "__main__":
    main()
