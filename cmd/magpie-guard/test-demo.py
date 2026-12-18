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
        ids = [t["ID"] for t in initial["rows"]]
        assert len(ids) == 2
        control("save", Enabled=True, Selected=ids, Model="gpt-5.6-sol", Expected="gpt-5.6-sol")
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
        print("PASS: demo 529, stop generation, separate roles, recheck, manual recovery, business")
    finally:
        server.send_signal(signal.SIGINT)
        server.wait(timeout=10)
