#!/usr/bin/env python3
"""Run a foreground task on macOS in a linked, detached Git worktree."""
from datetime import datetime, timedelta, timezone
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import time


def check(state):
    snapshot = json.loads(state.read_bytes())
    if snapshot["Schema"] != 1 or not snapshot["Enabled"]:
        raise ValueError("guard disabled")
    def eligible(record):
        if record["State"] != "passed":
            return False
        if not snapshot.get("Periodic"):
            return True
        checked = datetime.fromisoformat(record["Checked"].replace("Z", "+00:00"))
        return checked <= datetime.now(timezone.utc) < checked + timedelta(hours=snapshot["Hours"])

    if not any(eligible(r) for r in snapshot["Records"].values()):
        raise ValueError("no eligible source")
    stop = state.with_suffix(".json.stop")
    return snapshot.get("StopGeneration", ""), stop.read_bytes() if stop.exists() else b""


def run(state, tree, command):
    if not (tree / ".git").is_file() or tree in state.parents:
        raise ValueError("use a linked worktree separate from guard state")
    git = ["git", "-C", str(tree)]
    if subprocess.check_output(git + ["branch", "--show-current"]).strip():
        raise ValueError("use git worktree add --detach")
    if subprocess.check_output(git + ["status", "--porcelain"]).strip():
        raise ValueError("use a fresh clean worktree")
    initial = check(state)
    profile = """(version 1)
(allow default)
(deny file-write*)
(allow file-write* (subpath (param "TREE")))
(deny file-write* (literal (param "DOTGIT")))
(deny file-read* (subpath (param "GUARD")))
"""
    args = ["/usr/bin/sandbox-exec", "-D", "TREE=" + str(tree),
            "-D", "DOTGIT=" + str(tree / ".git"), "-D", "GUARD=" + str(state.parent),
            "-p", profile, *command]
    env = {"HOME": str(tree), "TMPDIR": str(tree), "PATH": "/usr/bin:/bin:/usr/sbin:/sbin"}
    proc = subprocess.Popen(args, cwd=tree, start_new_session=True, env=env)
    try:
        while proc.poll() is None:
            if check(state) != initial:
                return 75
            time.sleep(.10)
        return proc.returncode
    except (OSError, ValueError, KeyError):
        return 75
    finally:
        if proc.poll() is None:
            try:
                os.killpg(proc.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            proc.wait()
        subprocess.run(git + ["status", "--short"], check=True)


if __name__ == "__main__":
    if len(sys.argv) < 4:
        sys.exit("run-protected.py QUALITY_JSON WORKTREE COMMAND [ARGS...]")
    sys.exit(run(Path(sys.argv[1]).resolve(strict=True),
                 Path(sys.argv[2]).resolve(strict=True), sys.argv[3:]))
