"""Exercise the macOS runner with a disposable repository and detached checkout."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import time

source, tree = [Path(p).resolve(strict=True) for p in sys.argv[1:]]
assert (source / "example.txt").read_text() == "clean\n"
with tempfile.TemporaryDirectory() as temp:
    state = Path(temp) / "quality.json"
    state.write_text(json.dumps(dict(Schema=1, Enabled=True, Records={"A": {"State": "passed"}})))
    proc = subprocess.Popen([sys.executable, str(Path(__file__).with_name("run-protected.py")),
                             str(state), str(tree), "/bin/sh", "-c", """
if echo forbidden >> "$1/example.txt"; then exit 8; fi
echo review >> example.txt
sleep 4
echo late >> example.txt
""", "test", str(source)])
    for _ in range(100):
        if "review" in (tree / "example.txt").read_text() or proc.poll() is not None:
            break
        time.sleep(.02)
    state.with_suffix(".json.stop").write_text("stop")
    assert proc.wait(timeout=6) == 75
    assert (source / "example.txt").read_text() == "clean\n"
    assert (tree / "example.txt").read_text() == "clean\nreview\n"
    print("PASS: write denied outside worktree, stop received, diff preserved")
