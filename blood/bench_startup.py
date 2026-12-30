#!/usr/bin/env python3
"""Median startup and first-check-round latency over repeated launches.

Each trial gets a fresh port and state, on binaries already warmed by one
discarded launch (macOS validates code signatures on the first run of a new
executable, which otherwise swamps a sub-10 ms measurement).

Run: python3 blood/bench_startup.py [go-binary] [blood-binary] [trials]
"""
import http.client, json, os, pathlib, socket, statistics, subprocess, sys, tempfile, threading, time

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import bench_compare as bc


def free_port():
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def trial(binary, port, tmpdir, label):
    cfg = tmpdir / f"{label}-{port}.toml"
    cfg.write_text(bc.fixture_config(port))
    state = tmpdir / f"{label}-{port}-state.json"
    bc.Upstream.counts.clear()
    t0 = time.perf_counter()
    p = subprocess.Popen([str(binary), "-config", str(cfg), "-state", str(state)],
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    first = None
    ready = None
    try:
        deadline = time.time() + 4
        while time.time() < deadline:
            try:
                c = http.client.HTTPConnection("127.0.0.1", port, timeout=1)
                c.request("GET", "/api/state", headers={"Authorization": f"Bearer {bc.TOKEN}"})
                r = c.getresponse()
                raw = r.read()
                c.close()
                if r.status == 200:
                    if first is None:
                        first = (time.perf_counter() - t0) * 1000
                    st = json.loads(raw)
                    if len(st) == bc.N_SOURCES and all(v.get("items_count", 0) >= 1 for v in st.values()):
                        ready = (time.perf_counter() - t0) * 1000
                        break
            except Exception:
                pass
            time.sleep(0.001)
    finally:
        p.terminate()
        try:
            p.wait(timeout=2)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
        if state.exists():
            state.unlink()
    return first, ready


def measure(binary, label, tmpdir, trials):
    # discard one launch to warm the executable's pages/code-signing cache
    trial(binary, free_port(), tmpdir, label + "-warm")
    firsts, readies = [], []
    for _ in range(trials):
        f, r = trial(binary, free_port(), tmpdir, label)
        if f is not None:
            firsts.append(f)
        if r is not None:
            readies.append(r)
    return {
        "first_api_ms": {
            "median": round(statistics.median(firsts), 2),
            "min": round(min(firsts), 2),
            "max": round(max(firsts), 2),
            "n": len(firsts),
        },
        "ready_ms": {
            "median": round(statistics.median(readies), 2),
            "min": round(min(readies), 2),
            "max": round(max(readies), 2),
            "n": len(readies),
        },
    }


def run_comparison(go_bin, blood_bin, trials=9):
    go_bin = pathlib.Path(go_bin)
    blood_bin = pathlib.Path(blood_bin)
    # Run the fixture upstream in a separate process so its handler threads
    # don't contend with the poller for the GIL.
    up_port = free_port()
    env = os.environ.copy()
    env["PYTHONPATH"] = str(pathlib.Path(__file__).resolve().parent)
    up = subprocess.Popen([sys.executable, str(pathlib.Path(__file__).resolve().parent / "bench_compare.py"),
                           "--upstream", str(up_port)],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, env=env)
    try:
        deadline = time.time() + 5
        while time.time() < deadline:
            try:
                c = http.client.HTTPConnection("127.0.0.1", up_port, timeout=1)
                c.request("GET", "/data.json")
                r = c.getresponse()
                r.read()
                c.close()
                break
            except Exception:
                time.sleep(0.02)
        bc.UP_PORT = up_port
        tmp = pathlib.Path(tempfile.mkdtemp(prefix="checkdiff-startup-"))
        # Discard one launch per binary, then alternate trial order so OS
        # drift or background load doesn't systematically favour one side.
        for label, binary in (("go", go_bin), ("blood", blood_bin)):
            trial(binary, free_port(), tmp, label + "-warm")
            trial(binary, free_port(), tmp, label + "-warm2")
        rows = {"go": {"first": [], "ready": []}, "blood": {"first": [], "ready": []}}
        binaries = {"go": go_bin, "blood": blood_bin}
        for i in range(trials):
            order = ["go", "blood"] if i % 2 == 0 else ["blood", "go"]
            for label in order:
                f, r = trial(binaries[label], free_port(), tmp, label)
                if f is not None:
                    rows[label]["first"].append(f)
                if r is not None:
                    rows[label]["ready"].append(r)
        def summary(vals):
            return {
                "median": round(statistics.median(vals), 2),
                "min": round(min(vals), 2),
                "max": round(max(vals), 2),
                "n": len(vals),
            }
        res = {"fixture": {"sources": bc.N_SOURCES, "trials": trials}}
        for label in ("go", "blood"):
            res[label] = {
                "first_api_ms": summary(rows[label]["first"]),
                "ready_ms": summary(rows[label]["ready"]),
            }
        return res
    finally:
        up.terminate()
        up.wait(timeout=3)


def main():
    go_bin = sys.argv[1] if len(sys.argv) > 1 else bc.ROOT / "bin" / "checkdiff"
    blood_bin = sys.argv[2] if len(sys.argv) > 2 else "/tmp/checkdiff-blood-release"
    trials = int(sys.argv[3]) if len(sys.argv) > 3 else 9
    res = run_comparison(go_bin, blood_bin, trials)
    print(json.dumps(res, indent=2))


if __name__ == "__main__":
    main()
