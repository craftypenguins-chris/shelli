#!/usr/bin/env python3
"""Run the cumulative Shelli regression suite with isolated runtime directories."""
import argparse
import collections
from concurrent.futures import ThreadPoolExecutor, wait, FIRST_COMPLETED
import json
import os
from pathlib import Path
import re
import shutil
import signal
import stat
import subprocess
import sys
import tempfile
import threading
import time

ROOT = Path(__file__).resolve().parent.parent
TESTS = ROOT / "tests"
LOCAL = ("agent-execution", "daemon-lifecycle", "access-control",
         "managed-context", "managed-transitions", "managed-tasks")
REMOTE = ("agent-execution", "managed-context", "managed-transitions", "managed-tasks")


def options():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--jobs", type=int, default=8, help="maximum concurrent suites (default: 8; 1 runs sequentially)")
    p.add_argument("--race", action="store_true", help="also run uncached Go race tests")
    p.add_argument("--remote", action="store_true", help="also run unprivileged Teleport integration")
    p.add_argument("--privileged", action="store_true", help="also run real fresh sudo/Duo and Docker transitions (implies remote)")
    p.add_argument("--full", action="store_true", help="race, remote and privileged tiers")
    p.add_argument("--teleport", default=os.getenv("SHELLI_TEST_TELEPORT", ""))
    p.add_argument("--expect-host", default=os.getenv("SHELLI_TEST_HOST", ""))
    p.add_argument("--expect-user", default=os.getenv("SHELLI_TEST_USER", ""))
    p.add_argument("--container", default=os.getenv("SHELLI_TEST_CONTAINER", ""))
    p.add_argument("--log-dir", type=Path, default=Path("/tmp"),
                   help="parent for a new private log/results directory")
    args = p.parse_args()
    if not 1 <= args.jobs <= 64:
        p.error('--jobs must be between 1 and 64')
    args.race |= args.full
    args.privileged |= args.full
    args.remote |= args.privileged
    if args.remote:
        if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", args.teleport) or not args.expect_host or not args.expect_user:
            p.error("remote testing requires --teleport, --expect-host and --expect-user (or SHELLI_TEST_* variables)")
        if any(c in args.expect_host + args.expect_user for c in "\r\n\0|"):
            p.error("invalid expected identity")
        if not shutil.which("tsh"):
            p.error("tsh is required for remote testing")
    if args.privileged and (args.expect_user == "root" or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", args.container)):
        p.error("privileged testing requires a non-root initial user and --container NAME")
    if sys.platform != "linux":
        p.error("the comprehensive managed-context suite requires Linux")
    for command in ("go", "bash", "timeout", "realpath"):
        if not shutil.which(command):
            p.error("missing dependency: " + command)
    registered = {name + ".sh" for name in LOCAL} | {"run-all.sh"}
    actual = {path.name for path in TESTS.glob("*.sh")}
    if actual != registered:
        p.error(f"test inventory mismatch: unregistered={sorted(actual - registered)}, missing={sorted(registered - actual)}; update runner manifest")
    return args


def stop_group(process):
    # A test may have exited while leaving children in its process group.
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        return
    try:
        process.wait(timeout=3)
    except subprocess.TimeoutExpired:
        pass
    try:
        os.killpg(process.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    process.wait()


class Runner:
    def __init__(self, args):
        self.args = args
        args.log_dir.mkdir(parents=True, exist_ok=True)
        self.logs = Path(tempfile.mkdtemp(prefix="shelli-results-", dir=args.log_dir.resolve()))
        # Keep Unix socket paths short; do not use the user's TMPDIR.
        self.temp = Path(tempfile.mkdtemp(prefix="sr", dir="/tmp"))
        self.bin = self.temp / "shelli"
        self.results = []
        self.cancel = threading.Event()
        self.started = time.monotonic()
        self.preserve_runtime = False
        self.env = dict(os.environ)
        self.env["SHELLI_BIN"] = str(self.bin)
        self.env["TMPDIR"] = str(self.temp)
        self.env["LC_ALL"] = "C"
        print("Private test logs:", self.logs, flush=True)
        print(f"Maximum concurrent suites: {args.jobs}", flush=True)
        self.write_report()

    def save(self):
        counts = collections.Counter(item["status"] for item in self.results)
        report = {
            "counts": {key: counts[key] for key in ("passed", "failed", "skipped")},
            "interrupted": self.cancel.is_set(),
            "jobs": self.args.jobs,
            "elapsed_seconds": round(time.monotonic() - self.started, 3),
            "complete": False,
            "tests": self.results,
        }
        return report

    def write_report(self, complete=False):
        report = self.save()
        report["complete"] = complete
        path = self.logs / "results.json"
        tmp = self.logs / ".results.tmp"
        tmp.write_text(json.dumps(report, indent=2) + "\n")
        tmp.replace(path)

    def record(self, item):
        # Only the scheduler thread publishes results or touches results.json.
        self.results.append(item)
        if item.get("cleanup_failed"):
            self.preserve_runtime = True
        if item["status"] == "skipped":
            print(f"SKIP {item['name']}: {item['reason']}", flush=True)
        else:
            print(f"{item['status'].upper():4} {item['name']} ({item['duration_seconds']:.1f}s)", flush=True)
            if item["status"] == "failed":
                print("  See:", item.get("log", item.get("reason", "")), flush=True)
        self.write_report()

    @staticmethod
    def skipped(name, reason):
        return {"name": name, "status": "skipped", "duration_seconds": 0, "reason": reason}

    def skip(self, name, reason):
        self.record(self.skipped(name, reason))

    def cleanup_case(self, case, log):
        """Only inspect runtimes within this runner's private case directory."""
        if not self.bin.is_file():
            return True
        ok = True
        for parent, dirs, files in os.walk(case, followlinks=False):
            if Path(parent).name != f"shelli-{os.geteuid()}" or "shelli.sock" not in files:
                continue
            sock = Path(parent) / "shelli.sock"
            info = sock.lstat()
            if not stat.S_ISSOCK(info.st_mode) or info.st_uid != os.geteuid():
                continue  # e.g. access-control's deliberate non-socket fixture
            runtime = sock.parent
            if runtime.stat().st_mode & 0o777 != 0o700:
                # Only our own directory, intentionally relaxed by an access test.
                runtime.chmod(0o700)
            env = dict(self.env, TMPDIR=str(runtime.parent))
            try:
                result = subprocess.run([str(self.bin), "daemon", "stop", "--force"],
                                        env=env, stdout=log, stderr=log, timeout=20)
                ok &= result.returncode == 0
            except (OSError, subprocess.TimeoutExpired):
                ok = False
        return ok

    def run(self, name, command, seconds=300, cli=False):
        if self.cancel.is_set():
            return self.skipped(name, "interrupted")
        # Unique even when multiple workers start before any result is recorded.
        case = Path(tempfile.mkdtemp(prefix="c", dir=self.temp))
        logpath = self.logs / (name + ".log")
        env = dict(self.env, TMPDIR=str(case), SHELLI_TEST_TMP_ROOT=str(case))
        # Never let a test daemon use the operator's persistent config
        # (especially a production data directory or log path).
        config = case / "daemon.json"
        fd = os.open(config, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "w") as f:
            if name in ("local-managed-tasks", "remote-managed-tasks", "privileged-transitions"):
                f.write('{"policy":{"allow_filesystem_writes":true}}\n')
                env["SHELLI_TEST_FS_WRITE"] = "1"
            else:
                f.write("{}\n")
                env.pop("SHELLI_TEST_FS_WRITE", None)
        env["SHELLI_DAEMON_CONFIG"] = str(config)
        start = time.monotonic()
        rc = 1
        reason = ""
        cleanup_failed = False
        print(f"RUN  {name} (log: {logpath})", flush=True)
        with logpath.open("wb") as log:
            try:
                proc = subprocess.Popen(command, cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                                        stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
                deadline = time.monotonic() + seconds
                while True:
                    if self.cancel.is_set():
                        reason = "interrupted"
                        rc = 130
                        stop_group(proc)
                        break
                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        reason = "suite deadline exceeded"
                        rc = 124
                        stop_group(proc)
                        break
                    try:
                        rc = proc.wait(timeout=min(0.25, remaining))
                        break
                    except subprocess.TimeoutExpired:
                        continue
            except OSError as exc:
                reason = str(exc)
            finally:
                if cli:
                    try:
                        clean = self.cleanup_case(case, log)
                    except OSError as exc:
                        clean = False
                        reason += f"; cleanup: {exc}"
                    if not clean:
                        cleanup_failed = True
                        rc = rc or 1
                        reason += "; isolated daemon cleanup failed"
        item = {"name": name, "status": "passed" if rc == 0 else "failed",
                "duration_seconds": round(time.monotonic() - start, 3),
                "exit_code": rc, "log": str(logpath)}
        if cleanup_failed:
            item["cleanup_failed"] = True
        if reason:
            item["reason"] = reason.strip("; ")
        if name in ("go-test", "go-race"):
            counts = collections.Counter()
            for line in logpath.read_text(errors="replace").splitlines():
                try:
                    event = json.loads(line)
                except ValueError:
                    continue
                if event.get("Test") and event.get("Action") in ("pass", "fail", "skip"):
                    counts[event["Action"]] += 1
            item["go_test_events"] = dict(counts)
        return item

    def suite(self, label, script, extra=()):
        return self.run(label, ["bash", str(TESTS / (script + ".sh")), *extra],
                        seconds=600 if extra else 300, cli=True)

    def parallel(self, remote_args):
        # Schedule local checks as soon as possible. Remote suites need both
        # a successful build and a noninteractive Teleport preflight.
        built = False
        remote_ready = not self.args.remote
        remote_scheduled = False
        with ThreadPoolExecutor(max_workers=self.args.jobs) as pool:
            pending = {}

            def submit(name, function, *args, **kwargs):
                pending[pool.submit(function, name, *args, **kwargs)] = name

            if self.args.remote:
                submit("teleport-preflight", self.run,
                       ["tsh", "ssh", "--no-relogin", "--request-mode=off",
                        self.args.teleport, "true"], seconds=30)
            else:
                for script in REMOTE:
                    self.skip("remote-" + script, "remote not requested")
            submit("go-build", self.run, ["go", "build", "-o", str(self.bin), "."], seconds=600)
            submit("go-test", self.run, ["go", "test", "-count=1", "-json", "./..."], seconds=900)
            submit("go-vet", self.run, ["go", "vet", "./..."], seconds=600)
            if self.args.race:
                submit("go-race", self.run, ["go", "test", "-race", "-count=1", "-json", "./..."], seconds=900)
            else:
                self.skip("go-race", "not requested")
            build_finished = preflight_finished = False

            while pending:
                done, _ = wait(pending, timeout=0.25, return_when=FIRST_COMPLETED)
                for future in done:
                    name = pending.pop(future)
                    try:
                        item = future.result()
                    except Exception as exc:
                        item = {"name": name, "status": "failed", "duration_seconds": 0,
                                "exit_code": 1, "reason": repr(exc), "cleanup_failed": True}
                    self.record(item)
                    if name == "teleport-preflight":
                        preflight_finished = True
                        remote_ready = item["status"] == "passed"
                        if not remote_ready and not self.cancel.is_set():
                            print("Remote preflight failed. Check tsh status, renew your login with tsh login, and inspect the preflight log. No remote suites will start.", flush=True)
                    if name == "go-build":
                        build_finished = True
                        built = item["status"] == "passed"
                        for script in LOCAL:
                            label = "local-" + script
                            if built and not self.cancel.is_set():
                                submit(label, self.suite, script)
                            else:
                                self.skip(label, "interrupted" if self.cancel.is_set() else "build unavailable")
                if self.args.remote and build_finished and preflight_finished and not remote_scheduled:
                    remote_scheduled = True
                    for script in REMOTE:
                        label = "remote-" + script
                        if built and remote_ready and not self.cancel.is_set():
                            submit(label, self.suite, script, remote_args)
                        else:
                            reason = "interrupted" if self.cancel.is_set() else "build unavailable" if not built else "Teleport preflight failed"
                            self.skip(label, reason)
        return built, remote_ready

    def execute(self):
        finished = False
        # Signal handlers request cancellation. Workers stop their own
        # process groups and perform cleanup before the runtime is removed.
        def terminate(signum, frame):
            self.cancel.set()
        previous = {sig: signal.signal(sig, terminate) for sig in (signal.SIGINT, signal.SIGTERM)}
        try:
            remote_args = ("--teleport", self.args.teleport, "--expect-host", self.args.expect_host,
                           "--expect-user", self.args.expect_user)
            built, remote_ready = self.parallel(remote_args)
            privileged = [
                ("privileged-transitions", "managed-transitions",
                 (*remote_args, "--sudo", "--fresh-auth", "--container", self.args.container)),
                ("privileged-agent-execution", "agent-execution",
                 (*remote_args, "--sudo", "--container", self.args.container)),
            ]
            # Privileged suites never overlap each other or the worker pool.
            for label, script, extra in privileged:
                if built and remote_ready and self.args.privileged and not self.cancel.is_set():
                    print("Privileged test: approve sudo/Duo externally if prompted.", flush=True)
                    self.record(self.suite(label, script, extra))
                else:
                    reason = "interrupted" if self.cancel.is_set() else "privileged tier not requested" if not self.args.privileged else "build unavailable" if not built else "Teleport preflight failed"
                    self.skip(label, reason)
            finished = True
        except Exception:
            self.preserve_runtime = True
            raise
        finally:
            self.write_report(complete=finished and not self.cancel.is_set())
            if not self.preserve_runtime:
                shutil.rmtree(self.temp)
            else:
                print("Preserved runtime for manual cleanup:", self.temp, file=sys.stderr)
            for sig, handler in previous.items():
                signal.signal(sig, handler)
        report = self.save()
        counts = report["counts"]
        print(f"\nSuite totals: {counts['passed']} passed, {counts['failed']} failed, {counts['skipped']} skipped")
        print(f"Elapsed wall time: {report['elapsed_seconds']:.1f}s")
        print("Results:", self.logs / "results.json")
        return 130 if self.cancel.is_set() else int(bool(counts["failed"]))


if __name__ == "__main__":
    sys.exit(Runner(options()).execute())
