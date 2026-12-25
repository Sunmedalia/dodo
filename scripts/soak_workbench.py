#!/usr/bin/env python3
"""Multi-project / multi-PTY soak & stress test driving a compiled dodo binary.

Runs isolated headless daemons across multiple projects with sustained PTY output,
concurrent CLI/control workers, and event stream subscribers, measuring latency
percentiles (P50/P95/P99/max) and verifying zero leaked processes or sockets.
"""

from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import math
import os
from pathlib import Path
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import uuid


EMITTER_SOURCE = """import signal, sys, time
token, label = sys.argv[1], sys.argv[2]
running = True
def _stop(*_args):
    global running
    running = False
for sig_name in ("SIGTERM", "SIGHUP", "SIGINT"):
    sig = getattr(signal, sig_name, None)
    if sig is not None:
        signal.signal(sig, _stop)
seq = 0
pad = "0123456789abcdef" * 4
while running:
    seq += 1
    try:
        sys.stdout.write(f"\\x1b[36m[{label}]\\x1b[0m seq={seq} tok={token} {pad}\\n")
        sys.stdout.flush()
    except BrokenPipeError:
        break
    time.sleep(0.05)
"""


def format_shell_cmd(argv: list[str]) -> str:
    if os.name == "nt":
        return subprocess.list2cmdline(argv)
    return " ".join(shlex.quote(arg) for arg in argv)


def build_isolated_env(home_dir: Path, cfg_dir: Path, daemon_dir: Path) -> dict[str, str]:
    env = dict(os.environ)
    for key in (
        "DODO_CONFIG_DIR",
        "DODO_DAEMON_SOCK",
        "DODO_DAEMON_ID",
        "DODO_WORKSPACE_ID",
        "DODO_WORKSPACE_REF",
        "DODO_WORKSPACE_UID",
        "DODO_TAB_REF",
        "DODO_PANE_REF",
        "DODO_PANE_UID",
        "DODO_INBOX_FILE",
        "DODO_CLI",
        "SSH_CLIENT",
        "SSH_CONNECTION",
        "SSH_TTY",
    ):
        env.pop(key, None)
    env.update(
        HOME=str(home_dir),
        USERPROFILE=str(home_dir),
        XDG_CONFIG_HOME=str(cfg_dir),
        DODO_CONFIG_DIR=str(cfg_dir),
        APPDATA=str(cfg_dir),
        LOCALAPPDATA=str(cfg_dir),
        DODO_DAEMON_DIR=str(daemon_dir),
        TERM="xterm-256color",
    )
    return env


def run_cli(
    binary: str,
    env: dict[str, str],
    *args: str,
    cwd: Path | None = None,
    stdin_text: str | None = None,
    timeout: float = 20.0,
) -> tuple[subprocess.CompletedProcess[str], float]:
    t0 = time.perf_counter()
    proc = subprocess.run(
        [binary, *args],
        cwd=str(cwd) if cwd else None,
        env=env,
        input=stdin_text,
        capture_output=True,
        text=True,
        timeout=timeout,
    )
    elapsed_ms = (time.perf_counter() - t0) * 1000.0
    return proc, elapsed_ms


def parse_json_stdout(proc: subprocess.CompletedProcess[str], desc: str):
    if proc.returncode != 0:
        raise AssertionError(
            f"{desc} failed (rc={proc.returncode}):\nstdout: {proc.stdout}\nstderr: {proc.stderr}"
        )
    try:
        return json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        raise AssertionError(
            f"{desc} returned invalid JSON: {exc}\nstdout: {proc.stdout!r}\nstderr: {proc.stderr!r}"
        ) from exc


def percentile(sorted_vals: list[float], pct: float) -> float:
    if not sorted_vals:
        return 0.0
    if len(sorted_vals) == 1:
        return sorted_vals[0]
    k = (len(sorted_vals) - 1) * pct
    lo = math.floor(k)
    hi = math.ceil(k)
    if lo == hi:
        return sorted_vals[lo]
    return sorted_vals[lo] + (sorted_vals[hi] - sorted_vals[lo]) * (k - lo)


def summarize_latencies(samples_ms: list[float], errors: int, elapsed_sec: float) -> dict[str, object]:
    ordered = sorted(samples_ms)
    count = len(ordered)
    return {
        "count": count,
        "errors": errors,
        "ops_per_sec": round(count / elapsed_sec, 2) if elapsed_sec > 0 else 0.0,
        "min_ms": round(ordered[0], 2) if ordered else 0.0,
        "p50_ms": round(percentile(ordered, 0.50), 2),
        "p95_ms": round(percentile(ordered, 0.95), 2),
        "p99_ms": round(percentile(ordered, 0.99), 2),
        "max_ms": round(ordered[-1], 2) if ordered else 0.0,
    }


def list_unix_processes() -> list[tuple[int, int, str]]:
    if os.name == "nt":
        return []
    try:
        proc = subprocess.run(
            ["ps", "-eo", "pid=,ppid=,command="],
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        )
    except OSError:
        return []
    if proc.returncode != 0:
        return []
    rows: list[tuple[int, int, str]] = []
    for line in proc.stdout.splitlines():
        parts = line.strip().split(None, 2)
        if len(parts) < 3:
            continue
        try:
            rows.append((int(parts[0]), int(parts[1]), parts[2]))
        except ValueError:
            continue
    return rows


def collect_descendant_pids(root_pids: set[int]) -> set[int]:
    if not root_pids or os.name == "nt":
        return set(root_pids)
    children_by_ppid: dict[int, list[int]] = {}
    for pid, ppid, _cmd in list_unix_processes():
        children_by_ppid.setdefault(ppid, []).append(pid)
    seen = set(root_pids)
    stack = list(root_pids)
    while stack:
        cur = stack.pop()
        for child in children_by_ppid.get(cur, ()):
            if child not in seen:
                seen.add(child)
                stack.append(child)
    return seen


def find_leaked_processes(tracked_pids: set[int], run_token: str) -> list[dict[str, object]]:
    if os.name == "nt":
        return []
    my_pid = os.getpid()
    leaks: list[dict[str, object]] = []
    for pid, ppid, cmd in list_unix_processes():
        if pid == my_pid:
            continue
        if pid in tracked_pids or (run_token and run_token in cmd):
            leaks.append({"pid": pid, "ppid": ppid, "command": cmd})
    return leaks


def find_leaked_daemon_files(daemon_dir: Path) -> list[str]:
    if not daemon_dir.exists():
        return []
    leaked: list[str] = []
    for entry in sorted(daemon_dir.iterdir()):
        if entry.name.endswith(".sock") or entry.name.endswith(".json"):
            leaked.append(entry.name)
    return leaked


def force_cleanup_leaks(leaks: list[dict[str, object]]) -> None:
    if os.name == "nt":
        return
    for item in leaks:
        pid = int(item["pid"])
        try:
            os.kill(pid, signal.SIGKILL)
        except OSError:
            pass


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin", dest="binary", default="./dodo", help="Path to compiled dodo binary (default: ./dodo)")
    parser.add_argument("--quick", action="store_true", help="Fast smoke soak defaults (2 projects, 2 PTYs/project, 3s)")
    parser.add_argument("--projects", type=int, default=None, help="Number of isolated project daemons")
    parser.add_argument("--ptys-per-project", type=int, default=None, help="High-output terminal PTYs per project")
    parser.add_argument("--duration", type=float, default=None, help="Soak duration in seconds")
    parser.add_argument("--clients", type=int, default=None, help="Concurrent CLI worker threads per project")
    parser.add_argument("--max-p95-ms", type=float, default=2000.0, help="Fail if overall P95 latency exceeds ms (0 disables)")
    parser.add_argument("--json", dest="as_json", action="store_true", help="Print only structured JSON summary to stdout")
    parser.add_argument("--summary-json", type=Path, default=None, help="Optional file path to write JSON summary")
    parser.add_argument("--keep-temp", action="store_true", help="Keep isolated temporary directory on exit")
    args = parser.parse_args()

    if args.projects is None:
        args.projects = 2 if args.quick else 3
    if args.ptys_per_project is None:
        args.ptys_per_project = 2 if args.quick else 4
    if args.duration is None:
        args.duration = 3.0 if args.quick else 15.0
    if args.clients is None:
        args.clients = 2 if args.quick else 3

    if args.projects < 1 or args.ptys_per_project < 1 or args.clients < 1 or args.duration <= 0:
        parser.error("--projects, --ptys-per-project, --clients must be >= 1 and --duration > 0")
    return args


def run_soak(args: argparse.Namespace) -> dict[str, object]:
    binary_path = Path(args.binary).resolve()
    if not binary_path.is_file():
        raise FileNotFoundError(f"dodo binary not found at {binary_path}")
    binary = str(binary_path)

    tmp_parent = "/tmp" if os.name != "nt" and Path("/tmp").is_dir() else None
    tmp_root = Path(tempfile.mkdtemp(prefix="dodo-soak-", dir=tmp_parent))
    home_dir = tmp_root / "home"
    cfg_dir = tmp_root / "cfg"
    daemon_dir = tmp_root / "run"
    for d in (home_dir, cfg_dir, daemon_dir):
        d.mkdir(parents=True, exist_ok=True)

    config_path = cfg_dir / "config.json"
    cfg_data: dict[str, object] = {"sessionRestore": "auto"}
    if os.name != "nt":
        cfg_data["shell"] = "/bin/sh"
    config_path.write_text(json.dumps(cfg_data), encoding="utf-8")

    emitter_path = tmp_root / "pty_emitter.py"
    emitter_path.write_text(EMITTER_SOURCE, encoding="utf-8")
    env = build_isolated_env(home_dir, cfg_dir, daemon_dir)
    run_token = f"soak_{uuid.uuid4().hex[:10]}"

    ver_proc, _ = run_cli(binary, env, "--version", timeout=10.0)
    binary_version = ver_proc.stdout.strip() if ver_proc.returncode == 0 else "unknown"

    projects: list[dict[str, object]] = []
    tracked_pids: set[int] = set()
    event_procs: list[subprocess.Popen[str]] = []
    event_counts: dict[str, int] = {}

    try:
        setup_t0 = time.perf_counter()
        for p_idx in range(1, args.projects + 1):
            proj_dir = tmp_root / f"proj-{p_idx}"
            proj_dir.mkdir(parents=True, exist_ok=True)
            proc, _ = run_cli(
                binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json", "start"
            )
            started = parse_json_stdout(proc, f"start proj-{p_idx}")
            daemon_id = started["daemonId"]

            # Create a second workspace so each project exercises multi-workspace switching.
            proc_ws, _ = run_cli(
                binary, env,
                "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                "new-workspace", "-n", f"ws-extra-{p_idx}", "--kind", "terminal",
            )
            ws_resp = parse_json_stdout(proc_ws, f"new-workspace proj-{p_idx}")
            extra_ws_ref = ws_resp.get("workspace", {}).get("ref", "w2")

            # Switch back to w1 and spawn sustained high-output PTYs.
            proc_focus, _ = run_cli(
                binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "focus", "w1"
            )
            if proc_focus.returncode != 0:
                raise AssertionError(
                    f"focus w1 proj-{p_idx} failed (rc={proc_focus.returncode}):\n"
                    f"stdout: {proc_focus.stdout}\nstderr: {proc_focus.stderr}"
                )
            pane_refs: list[str] = []
            for t_idx in range(1, args.ptys_per_project + 1):
                axis_flag = "-x" if t_idx % 2 == 1 else "-v"
                label = f"p{p_idx}t{t_idx}"
                cmd = format_shell_cmd([sys.executable, str(emitter_path), run_token, label])
                proc_sp, _ = run_cli(
                    binary, env,
                    "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                    "split", axis_flag, "-k", "terminal", "--title", f"pty-{label}", "-d", "--cmd", cmd,
                )
                sp_resp = parse_json_stdout(proc_sp, f"split {label}")
                pane_ref = sp_resp["pane"].get("ref") or f"w1:t1:p{sp_resp['pane']['paneId']}"
                pane_refs.append(pane_ref)

            projects.append(
                {
                    "name": f"proj-{p_idx}",
                    "dir": proj_dir,
                    "daemon_id": daemon_id,
                    "extra_ws_ref": extra_ws_ref,
                    "pane_refs": pane_refs,
                }
            )

        # Wait briefly until every spawned PTY is emitting live output.
        output_verified = 0
        verify_deadline = time.monotonic() + 8.0
        pending_panes = [(proj["dir"], ref) for proj in projects for ref in proj["pane_refs"]]
        while pending_panes and time.monotonic() < verify_deadline:
            still_pending = []
            for proj_dir, ref in pending_panes:
                proc_cap, _ = run_cli(
                    binary, env,
                    "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                    "capture", "-t", ref, "-n", "20",
                )
                if proc_cap.returncode == 0 and run_token in proc_cap.stdout:
                    output_verified += 1
                else:
                    still_pending.append((proj_dir, ref))
            pending_panes = still_pending
            if pending_panes:
                time.sleep(0.1)
        if pending_panes:
            raise AssertionError(f"PTYs did not emit live output within timeout: {pending_panes}")

        # Snapshot daemon PIDs and active child processes before concurrent client soak.
        proc_daemons, _ = run_cli(binary, env, "mux", "--config", str(config_path), "--json", "ls", "--daemons")
        daemon_infos = parse_json_stdout(proc_daemons, "ls --daemons") or []
        daemon_pids = {
            int(d.get("PID") or d.get("pid"))
            for d in daemon_infos
            if isinstance(d, dict) and (d.get("PID") or d.get("pid"))
        }
        if len(daemon_pids) < args.projects:
            raise AssertionError(f"expected {args.projects} live daemon PIDs, got {daemon_pids} from {daemon_infos!r}")
        tracked_pids = collect_descendant_pids(daemon_pids)

        # Start one background event-stream subscriber per project for the soak window.
        ev_timeout_s = max(2, int(math.ceil(args.duration)))
        for proj in projects:
            ep = subprocess.Popen(
                [
                    binary, "mux", "--config", str(config_path), "--dir", str(proj["dir"]),
                    "--json", "events", "--timeout", f"{ev_timeout_s}s",
                ],
                env=env,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
            )
            event_procs.append(ep)

        setup_ms = (time.perf_counter() - setup_t0) * 1000.0

        # Run concurrent client CLI workers across all projects for args.duration seconds.
        stats_lock = threading.Lock()
        all_latencies: list[float] = []
        op_latencies: dict[str, list[float]] = {}
        op_errors: dict[str, int] = {}
        error_samples: list[str] = []

        def record_sample(op_name: str, ms: float, err_msg: str | None) -> None:
            with stats_lock:
                op_latencies.setdefault(op_name, [])
                op_errors.setdefault(op_name, 0)
                if err_msg:
                    op_errors[op_name] += 1
                    if len(error_samples) < 10:
                        error_samples.append(f"{op_name}: {err_msg}")
                else:
                    all_latencies.append(ms)
                    op_latencies[op_name].append(ms)

        soak_t0 = time.perf_counter()
        deadline = time.monotonic() + args.duration

        def client_worker(proj: dict[str, object], client_idx: int) -> None:
            proj_dir = proj["dir"]
            pane_refs: list[str] = proj["pane_refs"]  # type: ignore[assignment]
            extra_ws_ref = str(proj["extra_ws_ref"])
            step = 0
            while time.monotonic() < deadline:
                step += 1
                pane_ref = pane_refs[(client_idx + step) % len(pane_refs)]
                op_slot = (step + client_idx) % 8
                try:
                    if op_slot == 0:
                        op_name = "ls"
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json", "ls"
                        )
                        parsed = parse_json_stdout(proc, op_name)
                        if not parsed.get("workspaces"):
                            raise AssertionError("empty workspaces in ls")
                    elif op_slot == 1:
                        op_name = "list-panes"
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json", "list-panes"
                        )
                        parse_json_stdout(proc, op_name)
                    elif op_slot == 2:
                        op_name = "status"
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json", "status", "--no-ports"
                        )
                        parse_json_stdout(proc, op_name)
                    elif op_slot == 3:
                        op_name = "diagnostics"
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json", "diagnostics"
                        )
                        parsed = parse_json_stdout(proc, op_name)
                        if parsed.get("workspaces", 0) < 2:
                            raise AssertionError(f"unexpected diagnostics workspaces: {parsed}")
                    elif op_slot == 4:
                        op_name = "capture"
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                            "capture", "-t", pane_ref, "-n", "30",
                        )
                        parsed = parse_json_stdout(proc, op_name)
                        if "text" not in parsed:
                            raise AssertionError("capture missing text field")
                    elif op_slot == 5:
                        op_name = "focus-switch"
                        target = extra_ws_ref if step % 2 == 0 else pane_ref
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                            "focus", "-t", target,
                        )
                        parse_json_stdout(proc, op_name)
                    elif op_slot == 6:
                        op_name = "batch"
                        batch_req = json.dumps([{"action": "mux.list"}, {"action": "mux.diagnostics"}])
                        proc, ms = run_cli(
                            binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir),
                            "batch", "--stop-on-error", "-", stdin_text=batch_req,
                        )
                        parsed = parse_json_stdout(proc, op_name)
                        if not parsed.get("ok"):
                            raise AssertionError(f"batch failed: {parsed}")
                    else:
                        if client_idx == 0 and step % 16 == 7:
                            op_name = "save-session"
                            proc, ms = run_cli(
                                binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                                "save-session",
                            )
                            parsed = parse_json_stdout(proc, op_name)
                            if not parsed.get("ok"):
                                raise AssertionError(f"save-session ok=false: {parsed}")
                        else:
                            op_name = "resize"
                            dir_flag = "-R" if step % 2 == 0 else "-L"
                            proc, ms = run_cli(
                                binary, env, "mux", "--config", str(config_path), "--dir", str(proj_dir), "--json",
                                "resize", "-t", pane_ref, dir_flag, "--step", "0.02",
                            )
                            parse_json_stdout(proc, op_name)
                    record_sample(op_name, ms, None)
                except Exception as exc:
                    record_sample(op_name, 0.0, str(exc))

        total_workers = len(projects) * args.clients
        with ThreadPoolExecutor(max_workers=total_workers) as pool:
            futures = [
                pool.submit(client_worker, proj, ci)
                for proj in projects
                for ci in range(args.clients)
            ]
            for fut in futures:
                fut.result()

        soak_elapsed = time.perf_counter() - soak_t0

        # Refresh tracked descendant PIDs right before shutdown to catch all live PTY children.
        tracked_pids |= collect_descendant_pids(daemon_pids)

        # Wait for event stream subscribers to exit cleanly on timeout (rc 0 or 124).
        for idx, ep in enumerate(event_procs):
            try:
                out, _err = ep.communicate(timeout=5.0)
            except subprocess.TimeoutExpired:
                ep.terminate()
                out, _err = ep.communicate(timeout=3.0)
            lines = [ln for ln in (out or "").splitlines() if ln.strip()]
            event_counts[f"proj-{idx + 1}"] = len(lines)

        # Stop all daemons while high-output PTYs are still actively streaming.
        shutdown_t0 = time.perf_counter()
        kill_proc, _ = run_cli(binary, env, "--config", str(config_path), "--kill-all-daemons", "--force", timeout=25.0)
        if kill_proc.returncode != 0:
            raise AssertionError(
                f"--kill-all-daemons failed (rc={kill_proc.returncode}): {kill_proc.stdout} {kill_proc.stderr}"
            )
        shutdown_ms = (time.perf_counter() - shutdown_t0) * 1000.0

        # Poll up to 3s for OS process reaping and socket removal.
        leaked_procs: list[dict[str, object]] = []
        leaked_files: list[str] = []
        remaining_daemons: list[object] = []
        reap_deadline = time.monotonic() + 3.0
        while True:
            proc_rem, _ = run_cli(binary, env, "mux", "--config", str(config_path), "--json", "ls", "--daemons")
            remaining_daemons = parse_json_stdout(proc_rem, "post-shutdown ls --daemons") or []
            leaked_procs = find_leaked_processes(tracked_pids, run_token)
            leaked_files = find_leaked_daemon_files(daemon_dir)
            if not remaining_daemons and not leaked_procs and not leaked_files:
                break
            if time.monotonic() >= reap_deadline:
                break
            time.sleep(0.1)

        total_errors = sum(op_errors.values())
        overall = summarize_latencies(all_latencies, total_errors, soak_elapsed)
        per_op = {
            name: summarize_latencies(vals, op_errors.get(name, 0), soak_elapsed)
            for name, vals in sorted(op_latencies.items())
        }

        failures: list[str] = []
        if total_errors > 0:
            failures.append(f"{total_errors} CLI operation error(s): {error_samples[:3]}")
        if overall["count"] == 0:
            failures.append("zero successful operations recorded")
        if remaining_daemons:
            failures.append(f"remaining daemons after shutdown: {remaining_daemons}")
        if leaked_procs:
            failures.append(f"leaked child/daemon processes after shutdown: {leaked_procs}")
        if leaked_files:
            failures.append(f"leaked socket/metadata files after shutdown: {leaked_files}")
        if args.max_p95_ms > 0 and float(overall["p95_ms"]) > args.max_p95_ms:
            failures.append(f"overall P95 latency {overall['p95_ms']}ms exceeded budget {args.max_p95_ms}ms")

        return {
            "ok": len(failures) == 0,
            "mode": "quick" if args.quick else "full",
            "binary": binary,
            "binary_version": binary_version,
            "config": {
                "projects": args.projects,
                "ptys_per_project": args.ptys_per_project,
                "total_ptys": args.projects * args.ptys_per_project,
                "clients_per_project": args.clients,
                "duration_sec": args.duration,
                "max_p95_ms": args.max_p95_ms,
            },
            "timings": {
                "setup_ms": round(setup_ms, 2),
                "soak_sec": round(soak_elapsed, 2),
                "shutdown_ms": round(shutdown_ms, 2),
            },
            "ptys_output_verified": output_verified,
            "events_received": event_counts,
            "overall": overall,
            "operations": per_op,
            "leaks": {
                "remaining_daemons": len(remaining_daemons),
                "leaked_processes": leaked_procs,
                "leaked_socket_files": leaked_files,
            },
            "error_samples": error_samples,
            "failures": failures,
        }
    finally:
        for ep in event_procs:
            if ep.poll() is None:
                ep.kill()
                try:
                    ep.wait(timeout=2.0)
                except subprocess.TimeoutExpired:
                    pass
        try:
            run_cli(binary, env, "--config", str(config_path), "--kill-all-daemons", "--force", timeout=10.0)
        except Exception:
            pass
        leftover = find_leaked_processes(tracked_pids, run_token)
        if leftover:
            force_cleanup_leaks(leftover)
        if not args.keep_temp:
            shutil.rmtree(tmp_root, ignore_errors=True)


def print_text_summary(report: dict[str, object]) -> None:
    cfg = report["config"]
    overall = report["overall"]
    leaks = report["leaks"]
    timings = report["timings"]
    status = "PASS" if report["ok"] else "FAIL"
    print(f"Dodo Workbench Soak Summary [{status}] ({report['mode']})")
    print(f"  binary:   {report['binary']} ({report['binary_version']})")
    print(
        f"  topology: {cfg['projects']} project(s), {cfg['ptys_per_project']} PTY(s)/project "
        f"({cfg['total_ptys']} total, {report['ptys_output_verified']} verified), "
        f"{cfg['clients_per_project']} client(s)/project, {timings['soak_sec']}s soak"
    )
    print(
        f"  overall:  ops={overall['count']} errors={overall['errors']} "
        f"rate={overall['ops_per_sec']} ops/s "
        f"p50={overall['p50_ms']}ms p95={overall['p95_ms']}ms p99={overall['p99_ms']}ms max={overall['max_ms']}ms"
    )
    print(f"  timings:  setup={timings['setup_ms']}ms shutdown={timings['shutdown_ms']}ms")
    print(
        f"  leaks:    daemons={leaks['remaining_daemons']} "
        f"processes={len(leaks['leaked_processes'])} sockets={len(leaks['leaked_socket_files'])}"
    )
    print("  per-op latency (ms):")
    print(f"    {'OP':<14} {'N':>5} {'ERR':>4} {'P50':>8} {'P95':>8} {'MAX':>8}")
    for op_name, st in report["operations"].items():
        print(
            f"    {op_name:<14} {st['count']:>5} {st['errors']:>4} "
            f"{st['p50_ms']:>8.2f} {st['p95_ms']:>8.2f} {st['max_ms']:>8.2f}"
        )
    if report["failures"]:
        print("  failures:")
        for msg in report["failures"]:
            print(f"    - {msg}")


def main() -> int:
    args = parse_args()
    report = run_soak(args)
    if args.summary_json is not None:
        args.summary_json.parent.mkdir(parents=True, exist_ok=True)
        args.summary_json.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    if args.as_json:
        print(json.dumps(report, indent=2))
    else:
        print_text_summary(report)
    return 0 if report["ok"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
