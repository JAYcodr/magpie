"""Run against the bundled fake vendor only, with a new temporary profile."""
from pathlib import Path
import json
import signal
import subprocess
import sys
import tempfile
import time
import urllib.request
import urllib.error

root = Path(sys.argv[1]).resolve(strict=True)
with tempfile.TemporaryDirectory() as work:
    base = Path(work)
    (base / "bank").mkdir()
    active = root / "bank" / "active"
    bank = Path(active.read_text().strip()) if active.exists() else root / "bank" / "pinned"
    (base / "bank" / "pinned").symlink_to(bank)
    for name in ["start.sh", "magpie-guard"]:
        (base / name).symlink_to(root / name)
    server = subprocess.Popen([base / "start.sh", "--demo"], stdout=subprocess.PIPE, text=True)
    try:
        url, admin = server.stdout.readline().strip().split("/#")
        profile = next(base.glob("demo.*")) / ".config/magpie"
        key = (profile / "client.key").read_text()
        assert admin != key

        def post(path, body, headers):
            req = urllib.request.Request(url + path, json.dumps(body).encode(),
                                         {"Content-Type": "application/json", **headers})
            with urllib.request.urlopen(req, timeout=15) as response:
                return json.load(response)

        def control(action, **extra):
            return post("/control", dict(Action=action, **extra),
                        {"Origin": url, "X-Quality-Admin": admin})

        def wait(predicate):
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                state = control("status")
                if predicate(state):
                    return state
                time.sleep(.1)
            raise AssertionError("timed out")

        initial = control("status")
        assert initial["demo"] and not initial["state"]["Enabled"]
        assert not initial["state"]["Periodic"]
        assert [initial["state"][name] for name in ("Hours", "Lead", "Limit", "Retention")] == [24, 10, 30, 30]
        ids = [t["ID"] for t in initial["rows"]]
        assert len(ids) == 2
        control("save", Enabled=True, Selected=ids, Retention=30,
                Schedule=dict(Periodic=True, Hours=24, Lead=10, Limit=30), Model="gpt-5.6-sol", Expected="gpt-5.6-sol")
        state = wait(lambda v: v["count"] == 1 and len(v["state"]["Blocked"]) == 1)
        isolated = next(iter(state["state"]["Blocked"]))
        assert state["state"]["Blocked"][isolated] == "HTTP 529"
        assert (profile / "quality.json.stop").read_text() == state["state"]["StopGeneration"]
        try:
            post("/control", {"Action": "restore", "ID": isolated},
                 {"Origin": url, "X-Quality-Admin": key})
            raise AssertionError("business key was accepted for admin action")
        except urllib.error.HTTPError as e:
            assert e.code == 403
        control("recheck", ID=isolated)
        state = wait(lambda v: any(t["Record"]["State"] == "restore" for t in v["rows"]))
        assert state["count"] == 1
        record = next(t["Record"] for t in state["rows"] if t["ID"] == isolated)
        assert control("restore", ID=isolated, Batch=record["Batch"])["count"] == 2
        response = post("/v1/chat/completions",
                        {"model": "demo/gpt-5.6-sol", "messages": [{"role": "user", "content": "ping"}]},
                        {"Authorization": "Bearer " + key})
        assert response["choices"][0]["message"]["content"]
        def history(**filters):
            req = urllib.request.Request(url + "/control", json.dumps(dict(Action="export", **filters)).encode(),
                                         {"Origin": url, "X-Quality-Admin": admin, "Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=15) as stream:
                data = stream.read().decode()
                for private in [admin, key, *ids, (profile / "quality.json.local").read_text(), "ping", "Bearer ", "127.0.0.1"]:
                    assert private not in data
                return [json.loads(line) for line in data.splitlines()]

        timeline = history()
        probes = [e for e in timeline if e["Kind"] == "probe"]
        assert len(probes) == len({e["Request"] for e in probes}) == 8
        assert all(e["Retries"] == 0 and e["Attempt"] == 1 for e in probes)
        failure, = [e for e in probes if e["HTTP"] == 529]
        assert failure["Question"] == 2 and failure["Class"] == "http_529"
        interrupted = history(Source=isolated[:8], Batch=failure["Batch"])
        assert [e["HTTP"] for e in interrupted if e["Kind"] == "probe"] == [200, 529]
        assert any(e["Kind"] == "restore" for e in timeline)
        assert any(e["Kind"] == "business" and e["HTTP"] == 200 for e in timeline)
        state = control("status")
        assert state["state"]["Periodic"] and state["other"] == 8 and state["periodic"] == 0
        print("PASS: audit privacy, filters, 8 independent probes, 1 business, no premature renewal")
        print("PASS: demo 529, stop generation, separate roles, recheck, manual recovery, business")
    finally:
        server.send_signal(signal.SIGINT)
        server.wait(timeout=10)
