"""Exercise the Makefile and the remote activation command in a private home."""

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


class DeployTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.home = Path(temp.name).resolve()
        self.app = self.home / "vedetta"
        self.app.mkdir()
        self.binary = self.app / "vedetta"
        self.running = self.app / "running"
        self.tools = self.home / "bin"
        self.tools.mkdir()
        root = Path(__file__).resolve().parents[1]
        shutil.copy(root / "Makefile", self.home)
        shutil.copytree(root / "deploy", self.home / "deploy")
        (self.home / "Dockerfile").touch()
        (self.home / "build").mkdir()
        (self.app / "config.yml").touch()
        self.install(self.binary, "old")
        os.link(self.binary, self.running)
        self.install(self.home / "candidate", "new")
        self.tool("go", 'cp "$HOME/candidate" build/vedetta-arm64')
        # Signing timestamps can change without changing the executable.
        self.tool("codesign", """
case "$1" in
    --force) echo "# signature $$" >> "$6" ;;
    --verify) test -x "$3" ;;
    -d) echo "CDHash=$(grep -v '^# signature' "$3" | shasum | cut -d' ' -f1)" >&2 ;;
    *) exit 2 ;;
esac
""")
        self.tool("scp", 'cp "$1" "${2#target:}"')
        self.tool("ssh", 'test "$1" = target; shift; exec sh -c "$*"')
        self.tool("lsof", 'test "$PWD/vedetta" -ef "$PWD/running"')
        self.tool("curl", """
storage='{"recording_paused":false,"disk_low":false}'
if test -f "$HOME/pending" && test "$(cat "$HOME/pid")" = 124; then
    storage=$(head -1 "$HOME/pending")
    tail -n +2 "$HOME/pending" > "$HOME/next"
    mv "$HOME/next" "$HOME/pending"
    if test ! -s "$HOME/pending"; then mv "$HOME/pending" "$HOME/done"; fi
fi
printf '{"status":"ready","checks":{"initialized":true,"database":"ok","storage":%s}}\\n' "$storage"
""")
        self.tool("launchctl", """
case "$1" in
    print)
        if test -f "$HOME/probe-errors" && test "$(cat "$HOME/pid")" = 124; then
            n=$(cat "$HOME/probe-errors")
            echo $((n-1)) > "$HOME/probe-errors"
            if test "$n" = 1; then mv "$HOME/probe-errors" "$HOME/failed"; fi
            exit 1
        fi
        echo "    program = $HOME/vedetta/vedetta"
        echo "    pid = $(cat "$HOME/pid")"
        echo "    properties = keepalive | runatload"
        ;;
    kill)
        test "$2" = SIGTERM
        test "$3" = "gui/$(id -u)/com.vedetta"
        test ! -f "$HOME/reject-signal"
        test -x vedetta
        echo "$(./vedetta --version)" >> "$HOME/restarts"
        ln -f vedetta running
        echo $(($(cat "$HOME/pid") + 1)) > "$HOME/pid"
        ;;
    *) exit 2 ;;
esac
""")
        (self.home / "pid").write_text("123\n")

    def tool(self, name, body):
        path = self.tools / name
        path.write_text("#!/bin/sh\nset -eu\n" + body + "\n")
        path.chmod(0o700)

    @staticmethod
    def install(path, version):
        path.write_text(f'#!/bin/sh\ncase "$1" in --version) echo {version};; streams) test -f config.yml;; esac\n')
        path.chmod(0o700)

    def deploy(self):
        env = dict(os.environ, HOME=str(self.home), PATH=f"{self.tools}:/usr/bin:/bin:/usr/sbin:/sbin")
        return subprocess.run(
            ["make", "deploy", "DEPLOY_HOST=target", "CODESIGN_IDENTITY=test",
             "CODESIGN_IDENTIFIER=test", "VERSION=new"],
            cwd=self.home, env=env, text=True, capture_output=True, timeout=12,
        )

    def test_replaces_binary_before_graceful_restart(self):
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.binary.samefile(self.running))
        self.assertEqual((self.home / "restarts").read_text(), "new\n")

    def test_repeat_deploy_does_not_interrupt_recording(self):
        for _ in range(2):
            result = self.deploy()
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.home / "restarts").read_text(), "new\n")
        self.assertTrue(self.binary.samefile(self.running))
        self.assertEqual(len(list(self.app.glob(".deploy.*/previous"))), 1)

    def test_refused_signal_keeps_running_server_installed(self):
        (self.home / "reject-signal").touch()
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertTrue(self.binary.samefile(self.running))
        self.assertFalse((self.home / "restarts").exists())

    def test_failed_activation_restarts_previous_binary(self):
        (self.home / "probe-errors").write_text("3")
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual((self.home / "restarts").read_text(), "new\nold\n")
        self.assertTrue(self.binary.samefile(self.running))

    def test_bad_upload_does_not_stop_the_recorder(self):
        self.tool("scp", 'echo corrupt > "${2#target:}"')
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("upload checksum mismatch", result.stderr)
        self.assertTrue(self.binary.samefile(self.running))
        self.assertFalse((self.home / "restarts").exists())

    def test_configuration_rejected_before_switch(self):
        (self.app / "config.yml").unlink()
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("streams", result.stderr)
        self.assertTrue(self.binary.samefile(self.running))
        self.assertFalse((self.home / "restarts").exists())

    def test_unverified_process_cannot_skip_restart(self):
        self.running.unlink()
        self.install(self.running, "unrelated")
        before = self.binary.read_bytes()
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("could not verify", result.stderr)
        self.assertEqual(self.binary.read_bytes(), before)
        self.assertFalse((self.home / "restarts").exists())

    def test_waits_for_recording_volume_and_resume(self):
        (self.home / "pending").write_text(
            'null\n'
            '{"recording_paused":false,"disk_low":null}\n'
            '{"recording_paused":true,"disk_low":false}\n'
            '{"disk_low":false}\n'
        )
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue((self.home / "done").exists(), "reported success before storage was measured")
        self.assertEqual((self.home / "restarts").read_text(), "new\n")

    def test_transient_agent_lookup_does_not_restart_twice(self):
        (self.home / "probe-errors").write_text("1")
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((self.home / "restarts").read_text(), "new\n")
