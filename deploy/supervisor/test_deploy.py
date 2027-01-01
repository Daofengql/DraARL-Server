"""Exercise the actual deployment script with local HTTP and Supervisor boundaries."""
import hashlib
import gzip
import http.server
import io
import json
import os
from pathlib import Path
import shlex
import socket
import subprocess
import tarfile
import tempfile
import threading
import time
import unittest


SCRIPT = Path(__file__).with_name("deploy.sh")
OLD = "v2.0.1-alpha11"
NEW = "v2.0.1-alpha13"
ARCHIVE = "DraARL-linux-amd64.tar.gz"
FP_BASE = "v5:" + "a" * 64
FP_NEXT = "v5:" + "b" * 64


def binary(version, fingerprint=FP_BASE, support_check=True, support_hotreload=False):
    if support_check:
        help_text = "-migrate-only -migrate-check -schema-fingerprint"
    else:
        help_text = "-migrate-only"
    if support_hotreload:
        help_text += " -capabilities"
    caps = "migrate-only,migrate-check,schema-fingerprint,hotreload-v1" if support_hotreload else "migrate-only,migrate-check,schema-fingerprint"
    return f'''#!/bin/sh
case "$*" in
  -h) echo '{help_text}'; exit 0 ;;
  -capabilities) echo '{caps}'; exit 0 ;;
  -schema-fingerprint)
    echo '{fingerprint}'
    exit 0 ;;
  *-migrate-check*)
    if test -e "$DEPLOY_TEST_ROOT/running" && test "$(cat "$DEPLOY_TEST_ROOT/running")" = STOPPED && test ! -e "$DEPLOY_TEST_ROOT/allow-check-when-stopped"; then
      echo "pre-check must run before stopping service" >&2
      exit 7
    fi
    echo checked > "$DEPLOY_TEST_ROOT/migrate-check-ran"
    rc=0
    if test -e "$DEPLOY_TEST_ROOT/migrate-check-rc"; then
      rc=$(cat "$DEPLOY_TEST_ROOT/migrate-check-rc")
    fi
    echo "check rc=$rc fingerprint={fingerprint}"
    exit "$rc" ;;
  *-migrate-only*)
    test "$(cat "$DEPLOY_TEST_ROOT/running")" = STOPPED || exit 8
    echo invoked > "$DEPLOY_TEST_ROOT/migration-ran"
    if test -e "$DEPLOY_TEST_ROOT/migration-fails"; then
      echo partial-migration > "$DEPLOY_TEST_ROOT/database"
      exit 9
    fi
    echo migrated-database > "$DEPLOY_TEST_ROOT/database"
    exit 0 ;;
esac
printf "DraARL version {version} (build time: test)\\n"
'''.encode()


class DeploymentTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="draarl-deploy-test-")
        self.root = Path(self.temp.name)
        self.app = self.root / "app"
        self.app.mkdir()
        self.state = self.root / "state"
        self.state.mkdir()
        self.server = self.app / "server"
        self.server.write_bytes(binary(OLD))
        self.server.chmod(0o755)
        self.config = self.app / "config.yaml"
        self.config.write_text("existing production configuration\n")
        (self.root / "running").write_text(OLD)
        (self.root / "database").write_text("original-database\n")
        self.failed_version = None
        self.crash_after_first_ready_version = None
        self.ready_hits = {}
        self.release_binary = binary(NEW)
        self.release_master_binary = None
        self.bad_checksum = False
        self.extra_settings = {}
        fixture = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                running = (fixture.root / "running").read_text()
                if self.path == "/readyz":
                    if running in (fixture.failed_version, "STOPPED"):
                        self.send_response(503)
                        body = b'{"status":"degraded"}'
                    elif running == fixture.crash_after_first_ready_version:
                        count = fixture.ready_hits.get(running, 0) + 1
                        fixture.ready_hits[running] = count
                        if count == 1:
                            self.send_response(200)
                            body = b'{"status":"ok"}'
                        else:
                            (fixture.root / "running").write_text("STOPPED")
                            self.send_response(503)
                            body = b'{"status":"degraded"}'
                    else:
                        self.send_response(200)
                        body = b'{"status":"ok"}'
                elif self.path == "/api/platform/info":
                    self.send_response(200)
                    body = json.dumps({"data": {"version": running}}, separators=(",", ":")).encode()
                else:
                    self.send_response(404)
                    body = b"not found"
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_):
                pass

        self.http = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.http.serve_forever, daemon=True)
        self.thread.start()
        supervisor = self.root / "supervisorctl"
        supervisor.write_text('''#!/usr/bin/env python3
from pathlib import Path
import subprocess
import sys
root = Path(__file__).parent
assert sys.argv[1:3] == ["-c", str(root / "supervisor.ini")]
action = sys.argv[3]
assert action in ("stop", "start", "status") and sys.argv[4] == "DraARL:DraARL_00"
running = (root / "running").read_text()
if action == "status":
    if running == "STOPPED":
        print("DraARL:DraARL_00 STOPPED")
        sys.exit(3)
    print("DraARL:DraARL_00 RUNNING pid 1234, uptime 0:00:05")
    sys.exit(0)
if action == "stop":
    if (root / "stop-fails").exists():
        sys.exit(2)
    version = subprocess.check_output([str(root / "app/server"), "-v"], text=True).split()[2]
    if not (root / "stop-stuck").exists():
        (root / "running").write_text("STOPPED")
    with (root / "restarts").open("a") as log:
        log.write("stop " + version + "\\n")
elif action == "start":
    version = subprocess.check_output([str(root / "app/server"), "-v"], text=True).split()[2]
    (root / "running").write_text(version)
    with (root / "restarts").open("a") as log:
        log.write("start " + version + "\\n")
''')
        supervisor.chmod(0o755)
        self.base_url = f"http://127.0.0.1:{self.http.server_port}"
        self.supervisor = supervisor
        self.write_deploy_config()

    def write_deploy_config(self, **overrides):
        settings = {
            "APP_DIR": str(self.app),
            "STATE_DIR": str(self.state),
            "SUPERVISORCTL": str(self.supervisor),
            "SUPERVISOR_CONFIG": str(self.root / "supervisor.ini"),
            "SUPERVISOR_PROGRAM": "DraARL:DraARL_00",
            "HEALTH_URL": self.base_url + "/readyz",
            "VERSION_URL": self.base_url + "/api/platform/info",
            "HEALTH_ATTEMPTS": "3",
            "HEALTH_INTERVAL": "0.01",
            "HEALTH_STABILITY_DELAY": "0.02",
            "STOP_ATTEMPTS": "3",
            "STOP_INTERVAL": "0.01",
            "APP_CONFIG": str(self.config),
        }
        settings.update(self.extra_settings)
        settings.update(overrides)
        self.deploy_config = self.root / "deploy.conf"
        self.deploy_config.write_text("".join(f"{key}={shlex.quote(value)}\n" for key, value in settings.items()))

    def tearDown(self):
        self.http.shutdown()
        self.http.server_close()
        self.thread.join()
        self.temp.cleanup()

    def package(self):
        output = io.BytesIO()
        with tarfile.open(fileobj=output, mode="w") as archive:
            entry = tarfile.TarInfo("./DraARL-linux-amd64")
            entry.size = len(self.release_binary)
            archive.addfile(entry, io.BytesIO(self.release_binary))
            # Release packages contain a sample config; deployment must leave it alone.
            config = tarfile.TarInfo("./config.yaml")
            config.size = len(b"sample configuration")
            archive.addfile(config, io.BytesIO(b"sample configuration"))
            if self.release_master_binary is not None:
                master_entry = tarfile.TarInfo("./DraARL-master-linux-amd64")
                master_entry.size = len(self.release_master_binary)
                archive.addfile(master_entry, io.BytesIO(self.release_master_binary))
        return gzip.compress(output.getvalue(), mtime=0)

    def deploy(self, version=NEW):
        payload = self.package()
        result = subprocess.run(
            ["bash", str(SCRIPT), version],
            env={**os.environ, "DRAARL_DEPLOY_CONFIG": str(self.deploy_config), "DEPLOY_TEST_ROOT": str(self.root)},
            input=(f'{"0" * 64 if self.bad_checksum else hashlib.sha256(payload).hexdigest()}  {ARCHIVE}\n'.encode() + payload),
            capture_output=True, timeout=20,
        )
        result.stdout = result.stdout.decode()
        result.stderr = result.stderr.decode()
        self.assertEqual(self.config.read_text(), "existing production configuration\n")
        self.assertEqual(list(self.app.glob(".draarl-deploy.*")), [])
        self.assertEqual(list(self.app.glob(".server.rollback.*")), [])
        self.assertFalse((self.state / "backups").exists())
        return result

    def test_success_and_repeat_preserve_previous_program_and_configuration(self):
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(NEW))
        self.assertEqual((self.state / "server.previous").read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), NEW)
        self.assertEqual((self.state / "current-version").read_text().strip(), NEW)
        self.assertEqual((self.state / "schema-fingerprint").read_text().strip(), FP_BASE)
        self.assertIn("migration=applied", result.stdout)
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual((self.root / "restarts").read_text().splitlines(), ["stop " + OLD, "start " + NEW])
        self.assertEqual((self.state / "server.previous").read_bytes(), binary(OLD))
        self.assertEqual((self.root / "database").read_text(), "migrated-database\n")

    def test_skip_migration_when_check_ok_and_fingerprint_matches(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertTrue((self.root / "migrate-check-ran").exists())
        self.assertFalse((self.root / "migration-ran").exists())
        self.assertEqual((self.root / "database").read_text(), "original-database\n")
        self.assertIn("migration=skipped", result.stdout)

    def test_fingerprint_change_forces_migration_even_when_check_ok(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.release_binary = binary(NEW, fingerprint=FP_NEXT)
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertTrue((self.root / "migration-ran").exists())
        self.assertEqual((self.state / "schema-fingerprint").read_text().strip(), FP_NEXT)
        self.assertIn("migration=applied", result.stdout)

    def test_migrate_check_exit_10_forces_migration(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        (self.root / "migrate-check-rc").write_text("10")
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertTrue((self.root / "migration-ran").exists())
        self.assertIn("migration=applied", result.stdout)

    def test_migrate_check_error_aborts_before_stop(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        (self.root / "migrate-check-rc").write_text("1")
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("service was not stopped", result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "restarts").exists())
        self.assertFalse((self.root / "migration-ran").exists())
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_no_migration_readiness_failure_auto_rolls_back(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.failed_version = NEW
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Restored service " + OLD, result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "migration-ran").exists())
        self.assertFalse((self.state / "deployment-failed").exists())
        # Follow-up healthy deploy must not be blocked.
        self.failed_version = None
        follow_up = self.deploy()
        self.assertEqual(follow_up.returncode, 0, follow_up.stdout + follow_up.stderr)
        self.assertEqual((self.root / "running").read_text(), NEW)

    def test_crash_loop_caught_by_stability_recheck_and_rolls_back(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.crash_after_first_ready_version = NEW
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Stability re-check failed", result.stderr)
        self.assertIn("Restored service " + OLD, result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_force_migrate_overrides_skip(self):
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.write_deploy_config(FORCE_MIGRATE="1")
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertTrue((self.root / "migration-ran").exists())
        self.assertIn("FORCE_MIGRATE=1", result.stdout)

    def test_insufficient_disk_space_aborts_before_stop(self):
        self.write_deploy_config(MIN_FREE_MB="999999999")
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Insufficient free disk space", result.stderr)
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "restarts").exists())

    def test_stop_status_timeout_aborts_before_migration(self):
        (self.root / "stop-stuck").touch()
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("did not reach STOPPED state", result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "migration-ran").exists())
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_legacy_binary_without_migrate_check_still_migrates(self):
        self.release_binary = binary(NEW, support_check=False)
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertTrue((self.root / "migration-ran").exists())
        self.assertIn("migration=applied", result.stdout)

    def test_migration_log_pruning_keeps_latest(self):
        self.write_deploy_config(MIGRATION_LOG_KEEP="3")
        base_time = time.time() - 100
        for idx in range(5):
            log_path = self.state / f"migration-v1.0.{idx}.log"
            log_path.write_text(f"log {idx}\n")
            os.utime(log_path, (base_time + idx, base_time + idx))
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        remaining = sorted(p.name for p in self.state.glob("migration-*.log"))
        self.assertEqual(
            remaining,
            ["migration-v1.0.3.log", "migration-v1.0.4.log", f"migration-{NEW}.log"],
        )

    def test_failed_readiness_after_migration_stays_stopped_for_recovery(self):
        self.failed_version = NEW
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Service remains stopped", result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(NEW))
        self.assertEqual((self.root / "running").read_text(), "STOPPED")
        self.assertTrue((self.state / "deployment-failed").exists())
        self.assertNotIn("start " + OLD, (self.root / "restarts").read_text())
        self.assertNotEqual(self.deploy().returncode, 0)

    def test_stop_failure_keeps_old_service_without_running_migration(self):
        (self.root / "stop-fails").touch()
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "migration-ran").exists())
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_partial_migration_preserves_previous_program_and_does_not_restart(self):
        (self.root / "migration-fails").touch()
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "database").read_text(), "partial-migration\n")
        self.assertEqual((self.root / "running").read_text(), "STOPPED")
        self.assertTrue((self.state / "deployment-failed").exists())
        self.assertNotIn("start " + OLD, (self.root / "restarts").read_text())

    def test_bad_checksum_does_not_replace_or_restart(self):
        self.bad_checksum = True
        self.assertNotEqual(self.deploy().returncode, 0)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertFalse((self.root / "restarts").exists())

    def test_wrong_binary_version_does_not_replace_or_restart(self):
        self.release_binary = binary("v1.0.0")
        self.assertNotEqual(self.deploy().returncode, 0)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertFalse((self.root / "restarts").exists())

    def test_binary_without_migration_mode_does_not_stop_service(self):
        self.release_binary = binary(NEW).replace(b"-migrate-only -migrate-check -schema-fingerprint", b"old options")
        self.assertNotEqual(self.deploy().returncode, 0)
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "restarts").exists())
        self.assertFalse((self.root / "migration-ran").exists())

    def test_ssh_command_is_a_version_not_a_shell_command(self):
        self.assertEqual(self.deploy("v2.0.1; id").returncode, 2)
        self.assertFalse((self.root / "restarts").exists())

    def setup_mock_master(self, reload_rc=0, recover_rc=0):
        sock_path = self.root / "master.sock"
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        srv.bind(str(sock_path))
        srv.listen(1)
        self.addCleanup(lambda: (srv.close(), sock_path.unlink(missing_ok=True)))
        master_bin = self.root / "draarl-master"
        master_bin.write_text(f'''#!/usr/bin/env python3
from pathlib import Path
import subprocess
import sys
root = Path(__file__).parent
args = sys.argv[1:]
with (root / "master-calls").open("a") as log:
    log.write(" ".join(args) + "\\n")
if "-reload" in args:
    rc = {reload_rc}
    if rc == 0:
        version = subprocess.check_output([str(root / "app/server"), "-v"], text=True).split()[2]
        (root / "running").write_text(version)
        print(f"hot_reload_ok version={{version}} handoff_ms=12 restored_devices=2")
    elif rc == 20:
        print("hot_reload_failed phase=standby error=injected", file=sys.stderr)
    elif rc == 21:
        (root / "running").write_text("STOPPED")
        print("hot_reload_failed phase=activate error=injected", file=sys.stderr)
    elif rc == 22:
        print("hot_reload_failed phase=preflight error=listen_changed", file=sys.stderr)
    sys.exit(rc)
if "-recover" in args:
    rc = {recover_rc}
    if rc == 0:
        version = subprocess.check_output([str(root / "app/server"), "-v"], text=True).split()[2]
        (root / "running").write_text(version)
        print(f"recover_ok version={{version}} restored_devices=2")
    sys.exit(rc)
sys.exit(1)
''')
        master_bin.chmod(0o755)
        self.write_deploy_config(MASTER_BIN=str(master_bin), MASTER_CTL_SOCK=str(sock_path))

    def test_hot_reload_skips_supervisor_stop_and_migration(self):
        self.setup_mock_master(reload_rc=0)
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.release_binary = binary(NEW, support_hotreload=True)
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("mode=hot-reload", result.stdout)
        self.assertEqual((self.root / "running").read_text(), NEW)
        self.assertEqual(self.server.read_bytes(), self.release_binary)
        self.assertFalse((self.root / "restarts").exists())
        self.assertFalse((self.root / "migration-ran").exists())
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_hot_reload_standby_failure_restores_binary_with_zero_restarts(self):
        self.setup_mock_master(reload_rc=20)
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.release_binary = binary(NEW, support_hotreload=True)
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("stayed online uninterrupted", result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertFalse((self.root / "restarts").exists())
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_hot_reload_activate_failure_restores_and_recovers(self):
        self.setup_mock_master(reload_rc=21, recover_rc=0)
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.release_binary = binary(NEW, support_hotreload=True)
        result = self.deploy()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Recovered service " + OLD + " via draarl-master", result.stderr)
        self.assertEqual(self.server.read_bytes(), binary(OLD))
        self.assertEqual((self.root / "running").read_text(), OLD)
        self.assertIn("-recover", (self.root / "master-calls").read_text())
        self.assertFalse((self.state / "deployment-failed").exists())

    def test_hot_reload_listen_change_falls_back_to_supervisor_restart(self):
        self.setup_mock_master(reload_rc=22)
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.release_binary = binary(NEW, support_hotreload=True)
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("falling back to cold Supervisor restart", result.stderr)
        self.assertIn("mode=cold-restart", result.stdout)
        self.assertEqual((self.root / "running").read_text(), NEW)
        self.assertEqual((self.root / "restarts").read_text().splitlines(), ["stop " + OLD, "start " + NEW])

    def test_migration_required_bypasses_hot_reload_and_stops_supervisor(self):
        self.setup_mock_master(reload_rc=0)
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        (self.root / "migrate-check-rc").write_text("10")
        self.release_binary = binary(NEW, support_hotreload=True)
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("mode=cold-restart", result.stdout)
        self.assertTrue((self.root / "migration-ran").exists())
        self.assertFalse((self.root / "master-calls").exists())

    def test_rollback_hot_reload_switches_back_without_supervisor_restart(self):
        self.setup_mock_master(reload_rc=0)
        prev_bin = binary(OLD, support_hotreload=True)
        cur_bin = binary(NEW, support_hotreload=True)
        (self.state / "server.previous").write_bytes(prev_bin)
        (self.state / "server.previous").chmod(0o755)
        self.server.write_bytes(cur_bin)
        self.server.chmod(0o755)
        (self.root / "running").write_text(NEW)
        env = os.environ.copy()
        env["DRAARL_DEPLOY_CONFIG"] = str(self.deploy_config)
        env["DEPLOY_TEST_ROOT"] = str(self.root)
        result = subprocess.run(["bash", str(SCRIPT), "--rollback"], capture_output=True, text=True, env=env)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("Rolled back to " + OLD, result.stdout)
        self.assertIn("mode=hot-reload", result.stdout)
        self.assertEqual(self.server.read_bytes(), prev_bin)
        self.assertEqual((self.state / "server.previous").read_bytes(), cur_bin)
        self.assertEqual((self.state / "current-version").read_text().strip(), OLD)
        self.assertFalse((self.root / "restarts").exists())

    def test_rollback_cold_restart_switches_back(self):
        prev_bin = binary(OLD, support_hotreload=False)
        cur_bin = binary(NEW, support_hotreload=False)
        (self.state / "server.previous").write_bytes(prev_bin)
        (self.state / "server.previous").chmod(0o755)
        self.server.write_bytes(cur_bin)
        self.server.chmod(0o755)
        (self.root / "running").write_text(NEW)
        env = os.environ.copy()
        env["DRAARL_DEPLOY_CONFIG"] = str(self.deploy_config)
        env["DEPLOY_TEST_ROOT"] = str(self.root)
        result = subprocess.run(["bash", str(SCRIPT), "--rollback"], capture_output=True, text=True, env=env)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("Rolled back to " + OLD, result.stdout)
        self.assertIn("mode=cold-restart", result.stdout)
        self.assertEqual(self.server.read_bytes(), prev_bin)
        self.assertEqual((self.root / "restarts").read_text().splitlines(), ["stop " + NEW, "start " + OLD])

    def test_rollback_refused_when_deployment_failed_or_previous_missing(self):
        env = os.environ.copy()
        env["DRAARL_DEPLOY_CONFIG"] = str(self.deploy_config)
        env["DEPLOY_TEST_ROOT"] = str(self.root)
        missing = subprocess.run(["bash", str(SCRIPT), "--rollback"], capture_output=True, text=True, env=env)
        self.assertNotEqual(missing.returncode, 0)
        self.assertIn("server.previous", missing.stderr)

        (self.state / "server.previous").write_bytes(binary(OLD))
        (self.state / "deployment-failed").write_text("failed\n")
        locked = subprocess.run(["bash", str(SCRIPT), "--rollback"], capture_output=True, text=True, env=env)
        self.assertNotEqual(locked.returncode, 0)
        self.assertIn("migration failure", locked.stderr)

    def test_rollback_aborted_when_previous_migrate_check_fails(self):
        self.server.write_bytes(binary(NEW))
        self.server.chmod(0o755)
        (self.root / "running").write_text(NEW)
        (self.state / "server.previous").write_bytes(binary(OLD))
        (self.state / "server.previous").chmod(0o755)
        (self.root / "migrate-check-rc").write_text("10")
        env = os.environ.copy()
        env["DRAARL_DEPLOY_CONFIG"] = str(self.deploy_config)
        env["DEPLOY_TEST_ROOT"] = str(self.root)
        result = subprocess.run(["bash", str(SCRIPT), "--rollback"], capture_output=True, text=True, env=env)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("migrate-check failed", result.stderr)
        self.assertFalse((self.root / "restarts").exists())
        self.assertEqual((self.root / "running").read_text(), NEW)

    def test_normal_deploy_warns_when_master_binary_differs_without_overwriting(self):
        self.setup_mock_master(reload_rc=0)
        master_bin = self.root / "draarl-master"
        original_master = master_bin.read_bytes()
        (self.state / "schema-fingerprint").write_text(FP_BASE + "\n")
        self.release_binary = binary(NEW, support_hotreload=True)
        self.release_master_binary = original_master + b"\n# newer master\n"
        result = self.deploy()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("NOTICE: DraARL-master-linux-amd64 in release differs", result.stdout)
        self.assertEqual(master_bin.read_bytes(), original_master)


if __name__ == "__main__":
    unittest.main(verbosity=2)
