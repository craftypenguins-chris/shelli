#!/usr/bin/env python3
"""Run the cumulative Shelli regression suite with isolated runtime directories."""
import argparse
import collections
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
import time

ROOT = Path(__file__).resolve().parent.parent
TESTS = ROOT / "tests"
LOCAL = ("agent-execution", "daemon-lifecycle", "access-control",
         "managed-context", "managed-transitions", "managed-tasks")
REMOTE = ("agent-execution", "managed-context", "managed-transitions", "managed-tasks")


def options():
    p = argparse.ArgumentParser(description=__doc__)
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
        self.interrupted = False
        self.preserve_runtime = False
        self.env = dict(os.environ)
        self.env["SHELLI_BIN"] = str(self.bin)
        self.env["TMPDIR"] = str(self.temp)
        self.env["LC_ALL"] = "C"
        print("Private test logs:", self.logs, flush=True)
        self.write_report()

    def save(self):
        counts = collections.Counter(item["status"] for item in self.results)
        report = {
            "counts": {key: counts[key] for key in ("passed", "failed", "skipped")},
            "interrupted": self.interrupted,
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

    def skip(self, name, reason):
        self.results.append({"name": name, "status": "skipped", "duration_seconds": 0, "reason": reason})
        print(f"SKIP {name}: {reason}", flush=True)
        self.write_report()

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
        case = self.temp / f"c{len(self.results):02d}"
        case.mkdir(mode=0o700)
        logpath = self.logs / (name + ".log")
        env = dict(self.env, TMPDIR=str(case), SHELLI_TEST_TMP_ROOT=str(case))
        start = time.monotonic()
        rc = 1
        reason = ""
        print(f"RUN  {name} (log: {logpath})", flush=True)
        with logpath.open("wb") as log:
            try:
                proc = subprocess.Popen(command, cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                                        stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
                try:
                    rc = proc.wait(timeout=seconds)
                except subprocess.TimeoutExpired:
                    reason = "suite deadline exceeded"
                    rc = 124
                    stop_group(proc)
                except KeyboardInterrupt:
                    self.interrupted = True
                    reason = "interrupted"
                    rc = 130
                    stop_group(proc)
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
                        self.preserve_runtime = True
                        rc = rc or 1
                        reason += "; isolated daemon cleanup failed"
        item = {"name": name, "status": "passed" if rc == 0 else "failed",
                "duration_seconds": round(time.monotonic() - start, 3),
                "exit_code": rc, "log": str(logpath)}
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
        self.results.append(item)
        self.write_report()
        print(f"{item['status'].upper():4} {name} ({item['duration_seconds']:.1f}s)", flush=True)
        if rc:
            print("  See:", logpath, flush=True)
        return rc == 0

    def suite(self, label, script, extra=()):
        if self.interrupted:
            self.skip(label, "interrupted")
            return
        self.run(label, ["bash", str(TESTS / (script + ".sh")), *extra],
                 seconds=600 if self.args.remote else 300, cli=True)

    def execute(self):
        finished = False
        try:
            self.run("go-test", ["go", "test", "-count=1", "-json", "./..."], seconds=900)
            if not self.interrupted:
                self.run("go-vet", ["go", "vet", "./..."], seconds=600)
            else:
                self.skip("go-vet", "interrupted")
            if self.args.race and not self.interrupted:
                self.run("go-race", ["go", "test", "-race", "-count=1", "-json", "./..."], seconds=900)
            else:
                self.skip("go-race", "not requested or interrupted")
            built = False
            if not self.interrupted:
                built = self.run("go-build", ["go", "build", "-o", str(self.bin), "."], seconds=600)
            else:
                self.skip("go-build", "interrupted")
            for script in LOCAL:
                if built:
                    self.suite("local-" + script, script)
                else:
                    self.skip("local-" + script, "build unavailable")
            remote_args = ("--teleport", self.args.teleport, "--expect-host", self.args.expect_host,
                           "--expect-user", self.args.expect_user)
            for script in REMOTE:
                label = "remote-" + script
                if built and self.args.remote:
                    self.suite(label, script, remote_args)
                else:
                    self.skip(label, "remote not requested or build unavailable")
            if built and self.args.privileged:
                print("Privileged test: approve fresh sudo/Duo externally if prompted.", flush=True)
                self.suite("privileged-transitions", "managed-transitions",
                           (*remote_args, "--sudo", "--fresh-auth", "--container", self.args.container))
                # Retain the original unmanaged transition regression as well.
                self.suite("privileged-agent-execution", "agent-execution",
                           (*remote_args, "--sudo", "--container", self.args.container))
            else:
                self.skip("privileged-transitions", "privileged tier not requested or build unavailable")
                self.skip("privileged-agent-execution", "privileged tier not requested or build unavailable")
            finished = True
        except KeyboardInterrupt:
            self.interrupted = True
            self.preserve_runtime = True
        finally:
            self.write_report(complete=finished and not self.interrupted)
            if not self.preserve_runtime:
                shutil.rmtree(self.temp)
            else:
                print("Preserved runtime for manual cleanup:", self.temp, file=sys.stderr)
        counts = self.save()["counts"]
        print(f"\nSuite totals: {counts['passed']} passed, {counts['failed']} failed, {counts['skipped']} skipped")
        print("Results:", self.logs / "results.json")
        return 130 if self.interrupted else int(bool(counts["failed"]))


if __name__ == "__main__":
    # SIGTERM (e.g. CI cancellation) takes the same cleanup path as Ctrl+C.
    def terminate(signum, frame):
        raise KeyboardInterrupt
    signal.signal(signal.SIGTERM, terminate)
    sys.exit(Runner(options()).execute())
