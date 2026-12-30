#!/usr/bin/env python3
"""Compare the Go and Blood checkdiff servers on the same local fixture.

Measures binary size, startup, idle/peak RSS, HTTP throughput/latency,
CPU time and a scheduled second check round. Writes JSON to stdout.
Run from anywhere: python3 blood/bench_compare.py.
"""
import concurrent.futures as cf
import http.client
import json
import os
import pathlib
import shutil
import signal
import socket
import statistics
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = pathlib.Path(__file__).resolve().parent.parent
BLOOD_DIR = ROOT / "blood"
TOKEN = "bench-token"
N_SOURCES = 12

DATA_ITEMS = [{"id": f"item-{i}", "name": f"Item {i}", "url": f"https://example.com/item/{i}"} for i in range(20)]
PAGE_HTML = "<html><body><ul>" + "".join(f'<li class="item">Entry {i} — some text</li>' for i in range(20)) + "</ul></body></html>"
MAIN_TEXT = " ".join(f"Paragraph {i} with enough words to look like real content." for i in range(60))
MAIN_HTML = f"<html><body><main><h1>Bench page</h1><p>{MAIN_TEXT}</p></main></body></html>"
VALUE_JSON = json.dumps({"status": "2 spots left", "nested": {"count": 3}})

class QuietThreadingHTTPServer(ThreadingHTTPServer):
    daemon_threads = True
    request_queue_size = 128
    def handle_error(self, request, client_address):
        pass

class Upstream(BaseHTTPRequestHandler):
    counts = {}
    lock = threading.Lock()
    def log_message(self, *a):
        pass
    def _send(self, code, body=b"", ctype="application/json"):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)
    def do_GET(self):
        path = self.path.split("?", 1)[0]
        with self.lock:
            self.counts[path] = self.counts.get(path, 0) + 1
        if path == "/data.json":
            return self._send(200, json.dumps({"data": DATA_ITEMS}).encode())
        if path == "/value.json":
            return self._send(200, VALUE_JSON.encode())
        if path == "/page.html":
            return self._send(200, PAGE_HTML.encode(), "text/html")
        if path == "/main.html":
            return self._send(200, MAIN_HTML.encode(), "text/html")
        if path == "/ntfy":
            return self._send(200, b"{}")
        self._send(404, b"not found", "text/plain")
    def do_POST(self):
        path = self.path.split("?", 1)[0]
        n = int(self.headers.get("Content-Length") or 0)
        if n:
            self.rfile.read(n)
        if path == "/ntfy" or path.startswith("/ntfy/"):
            return self._send(200, b"{}")
        self._send(404, b"not found", "text/plain")

def fixture_config(listen_port):
    parts = [f'''[ntfy]
server = "http://127.0.0.1:{UP_PORT}"
topic = "bench-topic"

[web]
listen = "127.0.0.1:{listen_port}"
token = "{TOKEN}"

[check]
check_interval = "15s"
''']
    for i in range(5):
        parts.append(f'''[[sources]]
id = "json-{i}"
name = "JSON {i}"
type = "json"
url = "http://127.0.0.1:{UP_PORT}/data.json"
check_interval = "15s"
items_path = "data"
id_field = "id"
title_field = "name"
link_field = "url"
enabled = true
''')
    for i in range(3):
        parts.append(f'''[[sources]]
id = "html-{i}"
name = "HTML {i}"
type = "html"
url = "http://127.0.0.1:{UP_PORT}/page.html"
selector = "li.item"
check_interval = "15s"
enabled = true
''')
    for i in range(2):
        parts.append(f'''[[sources]]
id = "value-{i}"
name = "Value {i}"
type = "json_value"
url = "http://127.0.0.1:{UP_PORT}/value.json"
path = "status"
check_interval = "15s"
enabled = true
''')
    for i in range(2):
        parts.append(f'''[[sources]]
id = "llm-{i}"
name = "Page {i}"
type = "page_llm"
url = "http://127.0.0.1:{UP_PORT}/main.html"
selector = "main"
check_interval = "15s"
enabled = true
''')
    return "\n".join(parts)

def parse_cputime(s):
    s = s.strip()
    if "." in s:
        main, frac = s.split(".", 1)
    else:
        main, frac = s, "0"
    bits = main.split(":")
    seconds = 0.0
    mult = 1
    for b in reversed(bits):
        seconds += int(b) * mult
        mult *= 60
    return seconds + float("0." + frac)

def proc_sample(pid):
    out = subprocess.check_output(["ps", "-o", "rss=,time=", "-p", str(pid)], text=True).strip()
    rss_s, t = out.split(None, 1)
    return int(rss_s), parse_cputime(t)

def request_once(port, path, method="GET", body=None, timeout=5):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    headers = {"Authorization": f"Bearer {TOKEN}"}
    if body is not None:
        headers["Content-Type"] = "application/json"
    t0 = time.perf_counter()
    conn.request(method, path, body=body, headers=headers)
    resp = conn.getresponse()
    data = resp.read()
    conn.close()
    return resp.status, time.perf_counter() - t0, len(data)


def parse_ab(out):
    res = {}
    for line in out.splitlines():
        line = line.strip()
        if line.startswith("Complete requests:"):
            res["requests"] = int(line.split(":", 1)[1])
        elif line.startswith("Failed requests:"):
            res["failed"] = int(line.split(":", 1)[1])
        elif line.startswith("Non-2xx responses:"):
            res["non_2xx"] = int(line.split(":", 1)[1])
        elif line.startswith("Requests per second:"):
            res["rps"] = float(line.split(":", 1)[1].split()[0])
        elif line.startswith("Time per request:") and "across all" not in line:
            res["mean_ms"] = round(float(line.split(":", 1)[1].split()[0]), 2)
        elif line.startswith("Time per request:") and "across all" in line:
            res["across_all_ms"] = round(float(line.split(":", 1)[1].split()[0]), 2)
        elif line.startswith("50%") or line.startswith("95%") or line.startswith("99%"):
            bits = line.split()
            if len(bits) >= 2:
                res["p" + bits[0].rstrip("%") + "_ms"] = float(bits[1])
    return res

def load_burst(port, paths, n, concurrency=32):
    out = []
    for path in paths:
        out.append((path, ab_bench(port, path, n, concurrency)))
    return out

def ab_bench(port, path, n, concurrency):
    url = f"http://127.0.0.1:{port}{path}"
    cmd = ["ab", "-n", str(n), "-c", str(concurrency), "-k",
           "-H", f"Authorization: Bearer {TOKEN}", url]
    proc = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if proc.returncode != 0:
        return {"error": proc.stdout[-1000:]}
    return parse_ab(proc.stdout)

def warmup(binary, port, cfg, state):
    """Run one throwaway launch before measuring.

    macOS validates and page-caches a newly written executable on its
    first launch; that one-time OS cost (~0.2-0.4 s, noisy) otherwise
    dominates a single-digit-millisecond server startup.
    """
    if state.exists():
        state.unlink()
    proc = subprocess.Popen([str(binary), "-config", str(cfg), "-state", str(state)],
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        deadline = time.time() + 6
        while time.time() < deadline:
            try:
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=1)
                conn.request("GET", "/api/state", headers={"Authorization": f"Bearer {TOKEN}"})
                resp = conn.getresponse()
                resp.read()
                conn.close()
                if resp.status == 200:
                    break
            except Exception:
                pass
            time.sleep(0.005)
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
    if state.exists():
        state.unlink()


def measure(binary, port, label, tmpdir):
    cfg = tmpdir / f"{label}.toml"
    cfg.write_text(fixture_config(port))
    state = tmpdir / f"{label}-state.json"
    if state.exists():
        state.unlink()
    warmup(binary, port, cfg, state)
    rss_samples = []
    stop = threading.Event()
    def sampler(pid):
        while not stop.is_set():
            try:
                rss, _ = proc_sample(pid)
                rss_samples.append(rss)
            except Exception:
                pass
            time.sleep(0.05)
    Upstream.counts.clear()
    t_start = time.perf_counter()
    proc = subprocess.Popen([str(binary), "-config", str(cfg), "-state", str(state)],
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        # wait ready (server accepts + first check round done)
        ready = False
        ready_t = None
        deadline = time.time() + 12
        while time.time() < deadline:
            try:
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=1)
                conn.request("GET", "/api/state", headers={"Authorization": f"Bearer {TOKEN}"})
                resp = conn.getresponse()
                raw = resp.read()
                conn.close()
                if resp.status == 200:
                    if ready_t is None:
                        ready_t = time.perf_counter() - t_start
                    st = json.loads(raw)
                    if len(st) == N_SOURCES and all(v.get("items_count", 0) >= 1 for v in st.values()):
                        ready = True
                        break
            except Exception:
                pass
            time.sleep(0.002)
        ready_t = ready_t or (time.perf_counter() - t_start)
        t_ready = time.perf_counter() - t_start
        time.sleep(0.6)
        rss_idle, cpu_idle = proc_sample(proc.pid)
        thr = threading.Thread(target=sampler, args=(proc.pid,), daemon=True)
        thr.start()
        # HTTP load: overview + sources
        api = load_burst(port, ["/api/overview"], 3000, concurrency=32)
        cpu_after_api = proc_sample(proc.pid)[1]
        static = {"app_js": ab_bench(port, "/app.js", 1500, 32)}
        status_after_static, _, _ = request_once(port, "/api/overview")
        peak_rss_load = max(rss_samples) if rss_samples else rss_idle
        cpu_after_load = proc_sample(proc.pid)[1]
        # wait for a second scheduled round (interval 15s)
        initial_checks = sum(Upstream.counts.values())
        wait0 = time.perf_counter()
        second_ok = False
        deadline = time.time() + 24
        while time.time() < deadline:
            if sum(Upstream.counts.values()) >= initial_checks + N_SOURCES:
                second_ok = True
                break
            time.sleep(0.1)
        scheduler_wait_s = round(time.perf_counter() - wait0, 3)
        time.sleep(0.3)
        cpu_after_sched = proc_sample(proc.pid)[1]
        rss_after_sched = proc_sample(proc.pid)[0]
        peak_rss = max(rss_samples) if rss_samples else rss_idle
        stop.set()
        thr.join(timeout=1)
        upstream_counts = dict(Upstream.counts)
    finally:
        proc.send_signal(signal.SIGTERM)
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
        stop.set()
    return {
        "binary": str(binary),
        "size_bytes": binary.stat().st_size,
        "startup_ms": round(ready_t * 1000, 1),
        "ready_ms": round(t_ready * 1000, 1),
        "idle_rss_kb": rss_idle,
        "peak_rss_kb": peak_rss,
        "rss_after_sched_kb": rss_after_sched,
        "cpu_idle_to_api_s": round(cpu_after_api - cpu_idle, 3),
        "cpu_api_to_load_s": round(cpu_after_load - cpu_after_api, 3),
        "cpu_total_s": round(cpu_after_sched, 3),
        "cpu_scheduler_s": round(cpu_after_sched - cpu_after_load, 3),
        "api_load": api,
        "static_load": static,
        "second_round_ok": second_ok,
        "second_round_wait_s": scheduler_wait_s,
        "upstream_requests": upstream_counts,
        "final_overview_status": status_after_static,
    }

def build_binaries(tmpdir):
    go_bin = tmpdir / "checkdiff-go"
    blood_bin = tmpdir / "checkdiff-blood"
    subprocess.check_call(["go", "build", "-trimpath", "-o", str(go_bin), "."], cwd=ROOT)
    env = os.environ.copy()
    env["PATH"] = str(pathlib.Path.home() / ".local/blood") + ":" + env.get("PATH", "")
    subprocess.check_call(["blood", "build", "--release", "-o", str(blood_bin)], cwd=BLOOD_DIR, env=env, stdout=subprocess.DEVNULL)
    return go_bin, blood_bin

def main():
    if len(sys.argv) >= 3 and sys.argv[1] == "--upstream":
        # Standalone fixture server for bench_startup.py.
        global UP_PORT
        UP_PORT = int(sys.argv[2])
        up = QuietThreadingHTTPServer(("127.0.0.1", UP_PORT), Upstream)
        up.serve_forever()
        return
    tmpdir = pathlib.Path(tempfile.mkdtemp(prefix="checkdiff-bench-"))
    up = QuietThreadingHTTPServer(("127.0.0.1", 0), Upstream)
    UP_PORT = up.server_address[1]
    t = threading.Thread(target=up.serve_forever, daemon=True)
    t.start()
    try:
        go_bin, blood_bin = build_binaries(tmpdir)
        results = {
            "fixture": {"sources": N_SOURCES, "upstream_port": UP_PORT},
            "go": measure(go_bin, 19010, "go", tmpdir),
            "blood": measure(blood_bin, 19011, "blood", tmpdir),
        }
        # Replace the single-run startup figures with alternating-trial
        # medians from a separate-process upstream fixture.
        import bench_startup
        starts = bench_startup.run_comparison(go_bin, blood_bin, 7)
        for label in ("go", "blood"):
            results[label]["startup_ms"] = starts[label]["first_api_ms"]["median"]
            results[label]["ready_ms"] = starts[label]["ready_ms"]["median"]
            results[label]["startup_stats"] = starts[label]
        print(json.dumps(results, indent=2))
    finally:
        up.shutdown()
        shutil.rmtree(tmpdir, ignore_errors=True)

if __name__ == "__main__":
    main()
