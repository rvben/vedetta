"""Activate a staged macOS build under the existing Vedetta LaunchAgent."""

import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time

SERVICE = f"gui/{os.getuid()}/com.vedetta"
BINARY = Path.cwd() / "vedetta"


def run(*args):
    return subprocess.check_output(args, text=True, timeout=5).strip()


def code_hash(path):
    # Re-signing changes the signature timestamp even for the same code.
    run("codesign", "--verify", "--strict", path)
    info = subprocess.check_output(
        ["codesign", "-d", "--verbose=4", path],
        stderr=subprocess.STDOUT, text=True, timeout=15,
    )
    match = re.search(r"^CDHash=([a-f0-9]{40})$", info, re.MULTILINE)
    if not match:
        raise RuntimeError(f"missing code directory hash for {path}")
    return match[1]


def agent_pid():
    # launchd can briefly lose the job lookup during a transition.
    for attempt in range(3):
        try:
            info = run("launchctl", "print", SERVICE)
            break
        except subprocess.SubprocessError:
            if attempt == 2:
                raise
            time.sleep(0.2)
    fields = dict(re.findall(r"^\s*([a-z]+) = (.+)$", info, re.MULTILINE))
    properties = fields.get("properties", "").split(" | ")
    if fields.get("program") != str(BINARY) or "keepalive" not in properties:
        raise RuntimeError("expected the Vedetta KeepAlive agent at the install path")
    return int(fields["pid"]) if "pid" in fields else None


def ready(pid, port):
    if not pid:
        return False
    try:
        # Match the mapped executable and listener, even if an earlier
        # installation changed the file while its process was running.
        run("lsof", "-w", "-a", "-p", str(pid), "-d", "txt", "-Fp", BINARY)
        run("lsof", "-w", "-a", "-p", str(pid), f"-iTCP:{port}", "-sTCP:LISTEN", "-Fp")
        body = run("curl", "--noproxy", "*", "-fs", "--max-time", "2",
                   f"http://127.0.0.1:{port}/api/health/ready")
        report = json.loads(body)
        checks = report["checks"]
        storage = checks["storage"]
        return (
            report["status"] == "ready"
            and checks["initialized"] is True
            and checks["database"] == "ok"
            and storage["disk_low"] is False
            and storage["recording_paused"] is False
        )
    except (subprocess.SubprocessError, KeyError, TypeError, ValueError):
        return False


def activate(stage, digest, port):
    candidate = stage / "candidate"
    if hashlib.sha256(candidate.read_bytes()).hexdigest() != digest:
        raise RuntimeError("upload checksum mismatch")
    candidate.chmod(0o700)
    new_hash = code_hash(candidate)
    version = run(candidate, "--version")
    subprocess.run([candidate, "streams", "-config", "config.yml", "-json"],
                   stdout=subprocess.DEVNULL, check=True, timeout=15)
    old = agent_pid()
    if not ready(old, port):
        raise RuntimeError("could not verify the running server before deployment")
    if new_hash == code_hash(BINARY):
        print(f"{version} already running, keeping PID {old}")
        candidate.unlink()
        stage.rmdir()
        return
    previous = stage / "previous"
    os.link(BINARY, previous)
    print(f"Installing {version}, previous executable at {previous}", flush=True)
    # KeepAlive serializes the two writers. The old process continues
    # using its original vnode until it finalizes its recordings and exits.
    os.replace(candidate, BINARY)
    start = time.monotonic()
    try:
        run("launchctl", "kill", "SIGTERM", SERVICE)
        pid = wait_ready(port, old)
    except BaseException:
        os.replace(previous, BINARY)
        # A refused signal leaves the original writer running. If the
        # replacement is already running, restart it on the restored path.
        current = agent_pid()
        if current and current != old:
            run("launchctl", "kill", "SIGTERM", SERVICE)
        restored = wait_ready(port, current if current != old else None)
        print(f"Restored previous executable, PID {restored}", file=sys.stderr)
        raise
    print(f"Ready, PID {old} -> {pid} in {time.monotonic() - start:.2f}s")


def wait_ready(port, replaced):
    deadline = time.monotonic() + 60
    while time.monotonic() < deadline:
        pid = agent_pid()
        if pid != replaced and ready(pid, port):
            return pid
        time.sleep(0.2)
    raise RuntimeError("server did not become ready")


if __name__ == "__main__":
    # Finish activation or rollback even if the SSH connection closes.
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
    with BINARY.parent.joinpath(".deploy.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        activate(Path(sys.argv[1]), sys.argv[2], int(sys.argv[3]))
