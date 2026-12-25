#!/usr/bin/env python3
"""Cross-version binary upgrade & rollback compatibility harness for Dodo.

Compares --baseline-bin against --candidate-bin in isolated temporary directories.
When --baseline-bin and --baseline-tag are omitted, defaults to an offline
self-check using --candidate-bin for both sides. Optionally resolves or downloads
a prior release binary via --baseline-tag.
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import platform
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.error
import urllib.request
import zipfile


def detect_go_os_arch() -> tuple[str, str]:
    sys_name = platform.system().lower()
    if sys_name.startswith("darwin"):
        goos = "darwin"
    elif sys_name.startswith("linux"):
        goos = "linux"
    elif sys_name.startswith("windows") or os.name == "nt":
        goos = "windows"
    else:
        raise RuntimeError(f"unsupported OS for release lookup: {platform.system()}")

    mach = platform.machine().lower()
    if mach in ("x86_64", "amd64"):
        goarch = "amd64"
    elif mach in ("arm64", "aarch64"):
        goarch = "arm64"
    else:
        raise RuntimeError(f"unsupported arch for release lookup: {platform.machine()}")
    return goos, goarch


def extract_single_binary(archive_path: Path, dest_binary: Path, bin_name: str) -> Path:
    dest_binary.parent.mkdir(parents=True, exist_ok=True)
    if zipfile.is_zipfile(archive_path):
        with zipfile.ZipFile(archive_path, "r") as zf:
            names = zf.namelist()
            if bin_name not in names:
                raise RuntimeError(f"{archive_path} missing expected binary {bin_name!r} (entries={names})")
            data = zf.read(bin_name)
    else:
        with tarfile.open(archive_path, "r:gz") as tf:
            members = [m for m in tf.getmembers() if m.isfile() and m.name == bin_name]
            if len(members) != 1:
                raise RuntimeError(f"{archive_path} expected single root binary {bin_name!r}")
            extracted = tf.extractfile(members[0])
            if extracted is None:
                raise RuntimeError(f"failed to extract {bin_name!r} from {archive_path}")
            data = extracted.read()
    tmp_path = dest_binary.with_suffix(".tmp")
    tmp_path.write_bytes(data)
    if os.name != "nt":
        tmp_path.chmod(0o755)
    tmp_path.replace(dest_binary)
    return dest_binary


def resolve_baseline_from_tag(tag: str, repo: str, cache_dir: Path | None, tmp_root: Path) -> Path:
    raw_tag = tag.strip()
    norm_tag = raw_tag if raw_tag.startswith("v") else f"v{raw_tag}"
    ver = norm_tag.removeprefix("v")
    goos, goarch = detect_go_os_arch()
    ext = ".zip" if goos == "windows" else ".tar.gz"
    bin_name = "dodo.exe" if goos == "windows" else "dodo"
    archive_name = f"dodo_{ver}_{goos}_{goarch}{ext}"

    target_root = cache_dir if cache_dir is not None else (tmp_root / "baseline-cache")
    cached_bin = target_root / norm_tag / f"{goos}_{goarch}" / bin_name
    if cached_bin.is_file():
        return cached_bin

    # Check local dist/ first so offline release testing works without network.
    repo_root = Path(__file__).resolve().parent.parent
    local_archive = repo_root / "dist" / archive_name
    if local_archive.is_file():
        return extract_single_binary(local_archive, cached_bin, bin_name)

    url = f"https://github.com/{repo}/releases/download/{norm_tag}/{archive_name}"
    dl_archive = tmp_root / archive_name
    try:
        req = urllib.request.Request(url, headers={"User-Agent": "dodo-upgrade-compat/1"})
        with urllib.request.urlopen(req, timeout=30) as resp:
            dl_archive.write_bytes(resp.read())
    except (urllib.error.URLError, OSError) as exc:
        raise RuntimeError(
            f"failed to fetch baseline release {norm_tag} from {url}: {exc}. "
            "Pass --baseline-bin <path> or pre-populate dist/ / --cache-dir for offline runs."
        ) from exc
    return extract_single_binary(dl_archive, cached_bin, bin_name)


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
    stdin_text: str | None = None,
    timeout: float = 20.0,
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [binary, *args],
        env=env,
        input=stdin_text,
        capture_output=True,
        text=True,
        timeout=timeout,
    )


def parse_json_stdout(proc: subprocess.CompletedProcess[str], desc: str):
    if proc.returncode != 0:
        raise AssertionError(
            f"{desc} failed (rc={proc.returncode}):\nstdout: {proc.stdout}\nstderr: {proc.stderr}"
        )
    try:
        return json.loads(proc.stdout)
    except json.JSONDecodeError as exc:
        raise AssertionError(
            f"{desc} emitted invalid JSON: {exc}\nstdout: {proc.stdout!r}\nstderr: {proc.stderr!r}"
        ) from exc


def assert_mux_list_schema(data: object, desc: str) -> dict[str, object]:
    if not isinstance(data, dict):
        raise AssertionError(f"{desc}: expected JSON object, got {type(data).__name__}")
    for key in ("root", "workspaces", "totalPanes"):
        if key not in data:
            raise AssertionError(f"{desc}: missing required key {key!r} in {list(data.keys())}")
    workspaces = data["workspaces"]
    if not isinstance(workspaces, list) or len(workspaces) == 0:
        raise AssertionError(f"{desc}: expected non-empty workspaces list, got {workspaces!r}")
    for ws in workspaces:
        if not isinstance(ws, dict) or "id" not in ws or "title" not in ws or "panes" not in ws:
            raise AssertionError(f"{desc}: malformed workspace entry {ws!r}")
        for pane in ws["panes"]:
            if not isinstance(pane, dict) or "paneId" not in pane or "kind" not in pane:
                raise AssertionError(f"{desc}: malformed pane entry {pane!r}")
    return data


def assert_diagnostics_schema(data: object, desc: str) -> dict[str, object]:
    if not isinstance(data, dict):
        raise AssertionError(f"{desc}: expected JSON object, got {type(data).__name__}")
    for key in ("capturedAt", "workspaces", "session", "events", "inbox", "orchestration"):
        if key not in data:
            raise AssertionError(f"{desc}: missing required key {key!r} in {list(data.keys())}")
    if not isinstance(data["session"], dict):
        raise AssertionError(f"{desc}: session must be object")
    if not isinstance(data["events"], dict) or "currentSeq" not in data["events"]:
        raise AssertionError(f"{desc}: events missing currentSeq: {data['events']!r}")
    if not isinstance(data["inbox"], dict) or "totalMessages" not in data["inbox"]:
        raise AssertionError(f"{desc}: inbox missing totalMessages: {data['inbox']!r}")
    if not isinstance(data["orchestration"], dict) or "activeRuns" not in data["orchestration"]:
        raise AssertionError(f"{desc}: orchestration missing activeRuns: {data['orchestration']!r}")
    return data


def wait_for_workspace_titles(
    binary: str, env: dict[str, str], config: Path, proj_dir: Path, want_titles: set[str], timeout: float = 6.0
) -> dict[str, object]:
    deadline = time.monotonic() + timeout
    last_ls: dict[str, object] = {}
    while True:
        proc = run_cli(binary, env, "mux", "--config", str(config), "--dir", str(proj_dir), "--json", "ls")
        last_ls = assert_mux_list_schema(parse_json_stdout(proc, "poll mux ls"), "poll mux ls")
        titles = {str(w.get("title", "")) for w in last_ls["workspaces"]}  # type: ignore[index]
        if want_titles.issubset(titles):
            return last_ls
        if time.monotonic() >= deadline:
            raise AssertionError(f"expected workspaces {sorted(want_titles)} not restored, got {sorted(titles)}")
        time.sleep(0.1)


def daemon_id_of(entry: dict[str, object]) -> str:
    return str(entry.get("ID") or entry.get("id") or "")


def daemon_pid_of(entry: dict[str, object]) -> int:
    val = entry.get("PID") or entry.get("pid") or 0
    return int(val)  # type: ignore[arg-type]


def find_pane_by_title(ls_data: dict[str, object], title: str) -> dict[str, object] | None:
    for ws in ls_data.get("workspaces", []):  # type: ignore[union-attr]
        for pane in ws.get("panes", []):
            if pane.get("title") == title:
                return pane
    return None


def scenario_baseline_daemon_candidate_cli(
    baseline_bin: str, candidate_bin: str, env: dict[str, str], config: Path, proj: Path, self_check: bool
) -> dict[str, object]:
    proj.mkdir(parents=True, exist_ok=True)
    started = parse_json_stdout(
        run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "start"),
        "baseline mux start (scenario a)",
    )
    daemon_id = started["daemonId"]
    try:
        ls_data = assert_mux_list_schema(
            parse_json_stdout(
                run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "ls"),
                "candidate mux ls against baseline daemon",
            ),
            "candidate mux ls",
        )
        parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "list-panes"),
            "candidate mux list-panes",
        )
        parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "list-workspaces"),
            "candidate mux list-workspaces",
        )
        status_data = parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "status", "--no-ports"),
            "candidate mux status",
        )
        if not isinstance(status_data, dict) or "workspaces" not in status_data:
            raise AssertionError(f"candidate mux status missing workspaces: {status_data!r}")

        listed_txt = run_cli(candidate_bin, env, "--config", str(config), "--list-daemons")
        if listed_txt.returncode != 0 or daemon_id not in listed_txt.stdout:
            raise AssertionError(f"candidate --list-daemons missing baseline {daemon_id}: {listed_txt.stdout!r}")
        daemons_json = parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--json", "ls", "--daemons"),
            "candidate mux ls --daemons",
        ) or []
        if not any(daemon_id_of(d) == daemon_id for d in daemons_json):
            raise AssertionError(f"candidate ls --daemons missing {daemon_id}: {daemons_json!r}")

        # Diagnostics check (strict on self-check and modern baselines; tolerates explicit unsupported only on legacy baselines).
        diag_proc = run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "diagnostics")
        diag_supported = True
        if diag_proc.returncode == 0:
            assert_diagnostics_schema(parse_json_stdout(diag_proc, "candidate mux diagnostics"), "candidate mux diagnostics")
        elif not self_check and "unsupported" in (diag_proc.stderr + diag_proc.stdout).lower():
            diag_supported = False
        else:
            raise AssertionError(
                f"candidate mux diagnostics failed (rc={diag_proc.returncode}): out={diag_proc.stdout!r} err={diag_proc.stderr!r}"
            )

        # Control mutations via candidate CLI on baseline daemon.
        sp = parse_json_stdout(
            run_cli(
                candidate_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "split", "-x", "-k", "terminal", "--title", "cand-pane", "-d",
            ),
            "candidate mux split on baseline daemon",
        )
        pane_ref = sp["pane"].get("ref") or f"w1:t1:p{sp['pane']['paneId']}"
        cap = parse_json_stdout(
            run_cli(
                candidate_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "capture", "-t", pane_ref,
            ),
            "candidate mux capture",
        )
        if "text" not in cap:
            raise AssertionError(f"candidate capture missing text: {cap!r}")

        ren = run_cli(
            candidate_bin, env,
            "mux", "--config", str(config), "--dir", str(proj), "rename-workspace", "baseline-ws",
        )
        if ren.returncode != 0:
            raise AssertionError(f"candidate rename-workspace failed: {ren.stderr!r}")

        batch = parse_json_stdout(
            run_cli(
                candidate_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "batch", "--stop-on-error", "-",
                stdin_text=json.dumps([{"action": "mux.list"}]),
            ),
            "candidate mux batch",
        )
        if not batch.get("ok"):
            raise AssertionError(f"candidate batch failed: {batch!r}")

        # Exit code contracts: timeout=124 with valid JSON, missing target=1, --version=0, bad flag=2.
        wait_to = run_cli(
            candidate_bin, env,
            "mux", "--config", str(config), "--dir", str(proj), "--json",
            "wait", "-t", pane_ref, "--match", "NEVER_MATCH_COMPAT_TOKEN_999", "--timeout", "150ms",
        )
        if wait_to.returncode != 124:
            raise AssertionError(f"expected exit 124 on wait timeout, got {wait_to.returncode}: {wait_to.stdout!r} {wait_to.stderr!r}")
        wait_payload = json.loads(wait_to.stdout)
        if wait_payload.get("matched") is not False:
            raise AssertionError(f"expected matched=false on timeout payload: {wait_payload!r}")

        bad_target = run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "focus", "-t", "w1:p999999")
        if bad_target.returncode == 0:
            raise AssertionError("expected non-zero exit code for missing pane w1:p999999")

        ver_proc = run_cli(candidate_bin, env, "--version")
        if ver_proc.returncode != 0 or not ver_proc.stdout.startswith("dodo ") or ver_proc.stderr != "":
            raise AssertionError(f"--version contract failed: rc={ver_proc.returncode} out={ver_proc.stdout!r} err={ver_proc.stderr!r}")

        bad_flag = run_cli(candidate_bin, env, "--definitely-invalid-compat-flag")
        if bad_flag.returncode != 2 or bad_flag.stdout != "":
            raise AssertionError(f"invalid flag contract failed: rc={bad_flag.returncode} out={bad_flag.stdout!r}")

        return {
            "ok": True,
            "daemon_id": daemon_id,
            "initial_panes": ls_data["totalPanes"],
            "diagnostics_supported": diag_supported,
        }
    finally:
        run_cli(baseline_bin, env, "--config", str(config), "--kill-daemon", "--force", str(proj))


def scenario_candidate_daemon_baseline_cli(
    baseline_bin: str, candidate_bin: str, env: dict[str, str], config: Path, proj: Path
) -> dict[str, object]:
    proj.mkdir(parents=True, exist_ok=True)
    started = parse_json_stdout(
        run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "start"),
        "candidate mux start (scenario b)",
    )
    daemon_id = started["daemonId"]
    try:
        assert_mux_list_schema(
            parse_json_stdout(
                run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "ls"),
                "baseline mux ls against candidate daemon",
            ),
            "baseline mux ls",
        )
        parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "list-panes"),
            "baseline mux list-panes",
        )
        parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "list-workspaces"),
            "baseline mux list-workspaces",
        )
        status_data = parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "status", "--no-ports"),
            "baseline mux status",
        )
        if not isinstance(status_data, dict) or "workspaces" not in status_data:
            raise AssertionError(f"baseline mux status missing workspaces: {status_data!r}")

        listed_txt = run_cli(baseline_bin, env, "--config", str(config), "--list-daemons")
        if listed_txt.returncode != 0 or daemon_id not in listed_txt.stdout:
            raise AssertionError(f"baseline --list-daemons missing candidate {daemon_id}: {listed_txt.stdout!r}")

        # Control mutations via baseline CLI on candidate daemon.
        parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "new-workspace", "-n", "from-baseline", "--kind", "terminal",
            ),
            "baseline new-workspace on candidate daemon",
        )
        sp = parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "split", "-v", "-k", "terminal", "--title", "base-pane", "-d",
            ),
            "baseline split on candidate daemon",
        )
        pane_ref = sp["pane"].get("ref") or f"w2:t1:p{sp['pane']['paneId']}"
        parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "capture", "-t", pane_ref,
            ),
            "baseline capture on candidate daemon",
        )
        ls_after = assert_mux_list_schema(
            parse_json_stdout(
                run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "ls"),
                "baseline mux ls after mutations",
            ),
            "baseline mux ls after mutations",
        )
        if len(ls_after["workspaces"]) < 2 or find_pane_by_title(ls_after, "base-pane") is None:  # type: ignore[arg-type]
            raise AssertionError(f"baseline mutations not visible via ls: {ls_after!r}")

        wait_to = run_cli(
            baseline_bin, env,
            "mux", "--config", str(config), "--dir", str(proj), "--json",
            "wait", "-t", pane_ref, "--match", "NEVER_MATCH_COMPAT_TOKEN_999", "--timeout", "150ms",
        )
        if wait_to.returncode != 124:
            raise AssertionError(f"baseline wait timeout rc={wait_to.returncode}, want 124")

        diag = assert_diagnostics_schema(
            parse_json_stdout(
                run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "diagnostics"),
                "candidate diagnostics after baseline mutations",
            ),
            "candidate diagnostics",
        )
        if int(diag["workspaces"]) < 2:  # type: ignore[arg-type]
            raise AssertionError(f"candidate diagnostics did not observe baseline workspace: {diag!r}")

        return {"ok": True, "daemon_id": daemon_id, "workspaces_after": len(ls_after["workspaces"])}  # type: ignore[arg-type]
    finally:
        run_cli(candidate_bin, env, "--config", str(config), "--kill-daemon", "--force", str(proj))


def scenario_bidirectional_snapshot_upgrade_rollback(
    baseline_bin: str, candidate_bin: str, env: dict[str, str], config: Path, proj: Path
) -> dict[str, object]:
    sub_a = proj / "sub-a"
    sub_b = proj / "sub-b"
    sub_a.mkdir(parents=True, exist_ok=True)
    sub_b.mkdir(parents=True, exist_ok=True)
    custom_snap = proj.parent / "custom-roundtrip-snap.json"

    try:
        # 1. Upgrade path: baseline creates multi-workspace, multi-tab, custom CWD, hidden pane -> save -> stop(--keep-session).
        parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "start"),
            "baseline start (scenario c)",
        )
        if run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "rename-workspace", "upgrade-main").returncode != 0:
            raise AssertionError("baseline rename-workspace upgrade-main failed")
        sp_a = parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "split", "-x", "-k", "terminal", "-c", str(sub_a), "--title", "upg-term", "-d",
            ),
            "baseline split upg-term",
        )
        sp_hidden = parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "split", "-v", "-k", "terminal", "--title", "hidden-term", "-d",
            ),
            "baseline split hidden-term",
        )
        hidden_ref = sp_hidden["pane"].get("ref") or f"w1:t1:p{sp_hidden['pane']['paneId']}"
        if run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "hide", "-t", hidden_ref).returncode != 0:
            raise AssertionError("baseline hide hidden-term failed")
        parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "new-tab", "-k", "terminal", "--title", "upg-tab2",
            ),
            "baseline new-tab upg-tab2",
        )
        parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "new-workspace", "-n", "upgrade-extra", "--kind", "terminal",
            ),
            "baseline new-workspace upgrade-extra",
        )

        saved_base = parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "save-session"),
            "baseline save-session",
        )
        snap_path = Path(saved_base["path"])
        if not snap_path.is_file():
            raise AssertionError(f"baseline snapshot missing at {snap_path}")
        snap_doc = json.loads(snap_path.read_text(encoding="utf-8"))
        if not snap_doc.get("version") or len(snap_doc.get("workspaces", [])) < 2:
            raise AssertionError(f"unexpected baseline snapshot content: {snap_doc!r}")

        # Stop baseline preserving snapshot, then start candidate to auto-restore.
        stop_base = run_cli(
            baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "stop", "--force", "--keep-session"
        )
        if stop_base.returncode != 0:
            raise AssertionError(f"baseline stop --keep-session failed: {stop_base.stderr!r}")
        if not snap_path.is_file():
            raise AssertionError("baseline snapshot vanished after --keep-session stop")

        parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "start"),
            "candidate start (auto-restore baseline snapshot)",
        )
        ls_upgraded = wait_for_workspace_titles(
            candidate_bin, env, config, proj, {"upgrade-main", "upgrade-extra"}
        )
        upg_pane = find_pane_by_title(ls_upgraded, "upg-term")
        if upg_pane is None:
            raise AssertionError(f"candidate restore lost pane 'upg-term': {ls_upgraded!r}")
        if Path(str(upg_pane.get("cwd", ""))).resolve() != sub_a.resolve():
            raise AssertionError(f"upg-term CWD mismatch: got {upg_pane.get('cwd')!r}, want {str(sub_a)!r}")
        hid_pane = find_pane_by_title(ls_upgraded, "hidden-term")
        if hid_pane is None or not hid_pane.get("collapsed"):
            raise AssertionError(f"candidate restore lost hidden-term collapsed state: {hid_pane!r}")

        diag_upg = assert_diagnostics_schema(
            parse_json_stdout(
                run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "diagnostics"),
                "candidate diagnostics after upgrade restore",
            ),
            "candidate diagnostics after upgrade restore",
        )
        if int(diag_upg["session"].get("restoreFailed", 0)) != 0:  # type: ignore[union-attr]
            raise AssertionError(f"candidate upgrade restore reported failures: {diag_upg['session']!r}")

        # 2. Rollback path: candidate adds new workspace & pane -> saves snapshot (default + custom) -> stops -> baseline restores.
        parse_json_stdout(
            run_cli(
                candidate_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "new-workspace", "-n", "rollback-ws", "--kind", "terminal",
            ),
            "candidate new-workspace rollback-ws",
        )
        parse_json_stdout(
            run_cli(
                candidate_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "split", "-x", "-k", "terminal", "-c", str(sub_b), "--title", "rb-term", "-d",
            ),
            "candidate split rb-term",
        )
        parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "save-session"),
            "candidate save-session",
        )
        parse_json_stdout(
            run_cli(
                candidate_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "save-session", "--out", str(custom_snap),
            ),
            "candidate save-session --out",
        )
        stop_cand = run_cli(
            candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "stop", "--force", "--keep-session"
        )
        if stop_cand.returncode != 0:
            raise AssertionError(f"candidate stop --keep-session failed: {stop_cand.stderr!r}")

        parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "start"),
            "baseline start (rollback restore candidate snapshot)",
        )
        ls_rolled = wait_for_workspace_titles(
            baseline_bin, env, config, proj, {"upgrade-main", "upgrade-extra", "rollback-ws"}
        )
        rb_pane = find_pane_by_title(ls_rolled, "rb-term")
        if rb_pane is None:
            raise AssertionError(f"baseline rollback restore lost 'rb-term': {ls_rolled!r}")
        if Path(str(rb_pane.get("cwd", ""))).resolve() != sub_b.resolve():
            raise AssertionError(f"rb-term CWD mismatch after rollback: got {rb_pane.get('cwd')!r}, want {str(sub_b)!r}")

        # Verify explicit restore-session --file also works on rollback.
        restore_explicit = parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "restore-session", "--force", "--file", str(custom_snap),
            ),
            "baseline explicit restore-session --file",
        )
        if not restore_explicit.get("ok") or int(restore_explicit.get("workspaces", 0)) < 3:
            raise AssertionError(f"explicit rollback restore failed: {restore_explicit!r}")

        return {
            "ok": True,
            "snapshot_version": snap_doc.get("version"),
            "upgraded_workspaces": len(ls_upgraded["workspaces"]),  # type: ignore[arg-type]
            "rolled_back_workspaces": len(ls_rolled["workspaces"]),  # type: ignore[arg-type]
            "hidden_pane_preserved": True,
        }
    finally:
        run_cli(baseline_bin, env, "--config", str(config), "--kill-daemon", "--force", str(proj))
        run_cli(candidate_bin, env, "--config", str(config), "--kill-daemon", "--force", str(proj))
        custom_snap.unlink(missing_ok=True)


def scenario_unconfirmed_save_failure_preserves_state(
    baseline_bin: str, candidate_bin: str, env: dict[str, str], config: Path, proj: Path, self_check: bool
) -> dict[str, object]:
    proj.mkdir(parents=True, exist_ok=True)
    snap_path: Path | None = None
    dir_readonly = False
    blocker_dir = False

    try:
        started = parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "start"),
            "baseline start (scenario d)",
        )
        old_id = started["daemonId"]
        if run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "rename-workspace", "precious-state").returncode != 0:
            raise AssertionError("rename-workspace precious-state failed")
        parse_json_stdout(
            run_cli(
                baseline_bin, env,
                "mux", "--config", str(config), "--dir", str(proj), "--json",
                "split", "-x", "-k", "terminal", "--title", "precious-term", "-d",
            ),
            "split precious-term",
        )
        saved = parse_json_stdout(
            run_cli(baseline_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "save-session"),
            "initial save-session (scenario d)",
        )
        snap_path = Path(saved["path"])
        orig_snap_bytes = snap_path.read_bytes()

        daemons_before = parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--json", "ls", "--daemons"),
            "ls --daemons before save failure",
        ) or []
        old_pid = next((daemon_pid_of(d) for d in daemons_before if daemon_id_of(d) == old_id), 0)
        if old_pid <= 0:
            raise AssertionError(f"could not determine PID for {old_id}: {daemons_before!r}")

        # Induce an atomic save failure:
        # - On non-root Unix, chmod 0o500 on snapshot parent directory keeps the original snapshot file
        #   100% intact on disk while causing temp-file creation during save-session to fail with EACCES.
        # - On root/Windows fallback, place a non-empty directory at snap_path so atomic rename fails.
        can_use_readonly_dir = os.name != "nt" and hasattr(os, "geteuid") and os.geteuid() != 0
        if can_use_readonly_dir:
            os.chmod(snap_path.parent, stat.S_IRUSR | stat.S_IXUSR)
            dir_readonly = True
        else:
            snap_path.unlink()
            snap_path.mkdir(parents=True)
            (snap_path / "blocker").write_text("prevent atomic replace", encoding="utf-8")
            blocker_dir = True

        # Candidate CLI restart MUST fail without killing the baseline daemon or destroying the snapshot!
        failed_restart = run_cli(
            candidate_bin, env,
            "mux", "--config", str(config), "--dir", str(proj), "restart", "--force",
        )
        if failed_restart.returncode == 0:
            raise AssertionError(
                f"expected restart to fail when save-session cannot write, got rc=0 stdout={failed_restart.stdout!r}"
            )

        daemons_after_fail = parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--json", "ls", "--daemons"),
            "ls --daemons after failed restart",
        ) or []
        preserved = next((d for d in daemons_after_fail if daemon_id_of(d) == old_id), None)
        if preserved is None or daemon_pid_of(preserved) != old_pid:
            raise AssertionError(
                f"running daemon {old_id} (pid={old_pid}) was killed or replaced after save failure: {daemons_after_fail!r}"
            )

        ls_after_fail = assert_mux_list_schema(
            parse_json_stdout(
                run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "ls"),
                "mux ls after failed restart",
            ),
            "mux ls after failed restart",
        )
        ws_titles = [w.get("title") for w in ls_after_fail["workspaces"]]  # type: ignore[index]
        if "precious-state" not in ws_titles or find_pane_by_title(ls_after_fail, "precious-term") is None:
            raise AssertionError(f"live state lost on preserved daemon: {ls_after_fail!r}")

        snapshot_bytes_preserved = False
        if dir_readonly:
            if not snap_path.is_file() or snap_path.read_bytes() != orig_snap_bytes:
                raise AssertionError("previously committed session snapshot was altered or deleted on failed save")
            snapshot_bytes_preserved = True

        # Diagnostics should also record the save failure cleanly (when supported).
        diag_proc = run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "diagnostics")
        if diag_proc.returncode == 0:
            diag = assert_diagnostics_schema(parse_json_stdout(diag_proc, "diagnostics after save failure"), "diagnostics after save failure")
            if not diag["session"].get("lastSaveError"):  # type: ignore[union-attr]
                raise AssertionError(f"expected session.lastSaveError populated after failed save: {diag['session']!r}")
        elif self_check:
            raise AssertionError(f"diagnostics failed after save failure: {diag_proc.stderr!r}")

        # Restore writability and confirm retry restart upgrades cleanly to a new daemon preserving state.
        if dir_readonly:
            os.chmod(snap_path.parent, stat.S_IRWXU)
            dir_readonly = False
        if blocker_dir:
            shutil.rmtree(snap_path)
            blocker_dir = False

        restarted = parse_json_stdout(
            run_cli(candidate_bin, env, "mux", "--config", str(config), "--dir", str(proj), "--json", "restart", "--force"),
            "candidate mux restart after restoring writability",
        )
        new_id = restarted["daemonId"]
        if not new_id or new_id == old_id:
            raise AssertionError(f"expected fresh daemonId after retry restart: old={old_id} new={new_id}")

        ls_recovered = wait_for_workspace_titles(candidate_bin, env, config, proj, {"precious-state"})
        if find_pane_by_title(ls_recovered, "precious-term") is None:
            raise AssertionError(f"precious-term lost after retry restart: {ls_recovered!r}")

        return {
            "ok": True,
            "old_daemon_id": old_id,
            "new_daemon_id": new_id,
            "failure_mechanism": "readonly_parent_dir" if can_use_readonly_dir else "blocker_dir",
            "snapshot_bytes_preserved": snapshot_bytes_preserved,
        }
    finally:
        if snap_path is not None:
            if dir_readonly:
                try:
                    os.chmod(snap_path.parent, stat.S_IRWXU)
                except OSError:
                    pass
            if blocker_dir and snap_path.is_dir():
                shutil.rmtree(snap_path, ignore_errors=True)
        run_cli(candidate_bin, env, "--config", str(config), "--kill-daemon", "--force", str(proj))
        run_cli(baseline_bin, env, "--config", str(config), "--kill-daemon", "--force", str(proj))


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--candidate-bin", default="./dodo", help="Path to candidate dodo binary (default: ./dodo)")
    parser.add_argument("--baseline-bin", default=None, help="Optional path to baseline dodo binary")
    parser.add_argument("--baseline-tag", default=None, help="Optional prior release tag (e.g. v0.1.17) to locate/fetch")
    parser.add_argument("--repo", default="Sunmedalia/dodo", help="GitHub repo slug for --baseline-tag downloads")
    parser.add_argument("--cache-dir", type=Path, default=None, help="Optional cache directory for fetched baseline binaries")
    parser.add_argument("--json", dest="as_json", action="store_true", help="Print only structured JSON report to stdout")
    parser.add_argument("--keep-temp", action="store_true", help="Keep isolated temporary directory on exit")
    args = parser.parse_args()
    if args.baseline_bin and args.baseline_tag:
        parser.error("specify at most one of --baseline-bin or --baseline-tag")
    return args


def main() -> int:
    args = parse_args()
    candidate_path = Path(args.candidate_bin).resolve()
    if not candidate_path.is_file():
        print(f"error: candidate binary not found: {candidate_path}", file=sys.stderr)
        return 2
    candidate_bin = str(candidate_path)

    tmp_parent = "/tmp" if os.name != "nt" and Path("/tmp").is_dir() else None
    tmp_root = Path(tempfile.mkdtemp(prefix="dodo-compat-", dir=tmp_parent))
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
    env = build_isolated_env(home_dir, cfg_dir, daemon_dir)

    baseline_bin = candidate_bin
    mode = "self-check"
    try:
        if args.baseline_bin:
            base_path = Path(args.baseline_bin).resolve()
            if not base_path.is_file():
                raise FileNotFoundError(f"baseline binary not found: {base_path}")
            baseline_bin = str(base_path)
            mode = "explicit-baseline"
        elif args.baseline_tag:
            baseline_bin = str(resolve_baseline_from_tag(args.baseline_tag, args.repo, args.cache_dir, tmp_root))
            mode = f"release-tag:{args.baseline_tag}"

        self_check = baseline_bin == candidate_bin
        base_ver = run_cli(baseline_bin, env, "--version").stdout.strip()
        cand_ver = run_cli(candidate_bin, env, "--version").stdout.strip()

        t0 = time.perf_counter()
        results: dict[str, dict[str, object]] = {}
        failures: list[str] = []

        scenarios = [
            (
                "baseline_daemon_candidate_cli",
                lambda: scenario_baseline_daemon_candidate_cli(
                    baseline_bin, candidate_bin, env, config_path, tmp_root / "proj-a", self_check
                ),
            ),
            (
                "candidate_daemon_baseline_cli",
                lambda: scenario_candidate_daemon_baseline_cli(
                    baseline_bin, candidate_bin, env, config_path, tmp_root / "proj-b"
                ),
            ),
            (
                "bidirectional_snapshot_upgrade_rollback",
                lambda: scenario_bidirectional_snapshot_upgrade_rollback(
                    baseline_bin, candidate_bin, env, config_path, tmp_root / "proj-c"
                ),
            ),
            (
                "unconfirmed_save_failure_preserves_state",
                lambda: scenario_unconfirmed_save_failure_preserves_state(
                    baseline_bin, candidate_bin, env, config_path, tmp_root / "proj-d", self_check
                ),
            ),
        ]

        for name, fn in scenarios:
            st0 = time.perf_counter()
            try:
                res = fn()
                res["duration_ms"] = round((time.perf_counter() - st0) * 1000.0, 2)
                results[name] = res
            except Exception as exc:
                results[name] = {
                    "ok": False,
                    "error": str(exc),
                    "duration_ms": round((time.perf_counter() - st0) * 1000.0, 2),
                }
                failures.append(f"{name}: {exc}")

        # Final hygiene check: zero leftover daemons or socket files.
        run_cli(candidate_bin, env, "--config", str(config_path), "--kill-all-daemons", "--force")
        if baseline_bin != candidate_bin:
            run_cli(baseline_bin, env, "--config", str(config_path), "--kill-all-daemons", "--force")
        leftover_sockets = [p.name for p in sorted(daemon_dir.iterdir()) if p.name.endswith((".sock", ".json"))]
        if leftover_sockets:
            failures.append(f"leftover daemon files after cleanup: {leftover_sockets}")

        report = {
            "ok": len(failures) == 0,
            "mode": mode,
            "baseline_bin": baseline_bin,
            "baseline_version": base_ver,
            "candidate_bin": candidate_bin,
            "candidate_version": cand_ver,
            "duration_ms": round((time.perf_counter() - t0) * 1000.0, 2),
            "scenarios": results,
            "leftover_socket_files": leftover_sockets,
            "failures": failures,
        }

        if args.as_json:
            print(json.dumps(report, indent=2))
        else:
            status = "PASS" if report["ok"] else "FAIL"
            print(f"Dodo Upgrade/Rollback Compat [{status}] ({mode}, {report['duration_ms']}ms)")
            print(f"  baseline:  {baseline_bin} ({base_ver})")
            print(f"  candidate: {candidate_bin} ({cand_ver})")
            for sname, sres in results.items():
                mark = "PASS" if sres.get("ok") else "FAIL"
                print(f"  [{mark}] {sname} ({sres.get('duration_ms', 0)}ms)")
                if not sres.get("ok"):
                    print(f"         error: {sres.get('error')}")
            if leftover_sockets:
                print(f"  [FAIL] leftover sockets: {leftover_sockets}")
        return 0 if report["ok"] else 1
    finally:
        try:
            run_cli(candidate_bin, env, "--config", str(config_path), "--kill-all-daemons", "--force", timeout=10.0)
        except Exception:
            pass
        if baseline_bin != candidate_bin:
            try:
                run_cli(baseline_bin, env, "--config", str(config_path), "--kill-all-daemons", "--force", timeout=10.0)
            except Exception:
                pass
        if not args.keep_temp:
            shutil.rmtree(tmp_root, ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main())
