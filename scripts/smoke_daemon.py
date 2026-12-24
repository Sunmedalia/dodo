#!/usr/bin/env python3
"""End-to-end isolated daemon lifecycle & snapshot recovery smoke test for Dodo."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time


def run_cli(binary, env, *args, cwd=None, timeout=15):
    return subprocess.run(
        [binary, *args],
        cwd=str(cwd) if cwd else None,
        env=env,
        capture_output=True,
        text=True,
        timeout=timeout,
    )


def parse_json_stdout(proc, desc):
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


def main():
    binary = str(Path(sys.argv[1] if len(sys.argv) > 1 else "./dodo").resolve())
    tmp_dir = "/tmp" if os.name != "nt" and Path("/tmp").is_dir() else None
    tmp_root = Path(tempfile.mkdtemp(prefix="dodo-daemon-smoke-", dir=tmp_dir))
    home_dir = tmp_root / "home"
    daemon_dir = tmp_root / "run"
    ws1 = tmp_root / "ws-alpha"
    ws2 = tmp_root / "ws-beta"
    cfg_dir = tmp_root / "cfg"
    config = cfg_dir / "config.json"

    for d in (home_dir, daemon_dir, ws1, ws2, cfg_dir):
        d.mkdir(parents=True, exist_ok=True)
    cfg_data = {"sessionRestore": "auto"}
    if os.name != "nt":
        cfg_data["shell"] = "/bin/sh"
    config.write_text(json.dumps(cfg_data), encoding="utf-8")

    env = dict(os.environ)
    for k in ("DODO_DAEMON_SOCK", "DODO_DAEMON_ID", "DODO_PANE_UID", "SSH_CLIENT", "SSH_CONNECTION", "SSH_TTY"):
        env.pop(k, None)
    env.update(
        HOME=str(home_dir),
        XDG_CONFIG_HOME=str(cfg_dir),
        DODO_DAEMON_DIR=str(daemon_dir),
        TERM="xterm-256color",
    )

    try:
        # 1. Start isolated headless daemon for ws1 and verify mux RPC & workspace rename.
        started = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "start"),
            "mux start ws1",
        )
        old_id = started["daemonId"]
        if not old_id:
            raise AssertionError(f"missing daemonId in start output: {started}")

        ren = run_cli(
            binary, env,
            "mux", "--config", str(config), "--dir", str(ws1),
            "rename-workspace", "alpha-work",
        )
        if ren.returncode != 0:
            raise AssertionError(f"rename-workspace failed: rc={ren.returncode} err={ren.stderr}")

        # 2. Save once to discover the exact snapshot path, then make snapshot path non-replaceable
        #    by placing a non-empty directory at the target path.
        saved = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "save-session"),
            "mux save-session",
        )
        snap_path = Path(saved["path"])
        if not snap_path.is_file():
            raise AssertionError(f"expected saved snapshot at {snap_path}")
        snap_path.unlink()
        snap_path.mkdir(parents=True)
        (snap_path / "blocker").write_text("prevent rename", encoding="utf-8")

        # 3. Restart must FAIL when snapshot cannot be replaced, AND original daemon ID must stay reachable!
        failed_restart = run_cli(
            binary, env,
            "mux", "--config", str(config), "--dir", str(ws1),
            "restart", "--force",
        )
        if failed_restart.returncode == 0:
            raise AssertionError(
                f"expected restart to fail when snapshot path is blocked, got rc=0 stdout={failed_restart.stdout!r}"
            )

        listed_after_fail = run_cli(binary, env, "--config", str(config), "--list-daemons")
        if listed_after_fail.returncode != 0 or old_id not in listed_after_fail.stdout:
            raise AssertionError(
                f"old daemon {old_id} should remain reachable after failed restart:\n{listed_after_fail.stdout}\n{listed_after_fail.stderr}"
            )
        ls_after_fail = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "ls"),
            "mux ls after failed restart",
        )
        ws_titles = [w.get("title") for w in ls_after_fail.get("workspaces", [])]
        if "alpha-work" not in ws_titles:
            raise AssertionError(f"expected alpha-work still live on old daemon {old_id}, got {ws_titles}")

        # 4. Restore writability and retry restart -> succeeds with NEW daemon ID and preserves workspace name!
        shutil.rmtree(snap_path)
        restarted = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "restart", "--force"),
            "mux restart after restoring writability",
        )
        new_id = restarted["daemonId"]
        if not new_id or new_id == old_id:
            raise AssertionError(f"expected new daemon ID after restart: old={old_id} new={new_id}")

        # Poll briefly in case async workspace metadata settles right after startup.
        deadline = time.monotonic() + 5
        restored_titles = []
        while time.monotonic() < deadline:
            ls_after_restart = parse_json_stdout(
                run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "ls"),
                "mux ls after restart",
            )
            restored_titles = [w.get("title") for w in ls_after_restart.get("workspaces", [])]
            if "alpha-work" in restored_titles:
                break
            time.sleep(0.1)
        if "alpha-work" not in restored_titles:
            raise AssertionError(f"expected restored workspace 'alpha-work' on new daemon {new_id}, got {restored_titles}")

        # 5. Second independent project daemon + --list-daemons + --kill-daemon + --kill-all-daemons isolation.
        started2 = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws2), "--json", "start"),
            "mux start ws2",
        )
        id2 = started2["daemonId"]
        listed_both = run_cli(binary, env, "--config", str(config), "--list-daemons")
        if listed_both.returncode != 0 or new_id not in listed_both.stdout or id2 not in listed_both.stdout:
            raise AssertionError(f"expected both daemons ({new_id}, {id2}) listed:\n{listed_both.stdout}")

        # Stop ws1 with --keep-session -> stops ws1 daemon while keeping snapshot on disk.
        keep_stop = run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "stop", "--force", "--keep-session")
        if keep_stop.returncode != 0:
            raise AssertionError(f"mux stop --keep-session ws1 failed: rc={keep_stop.returncode} err={keep_stop.stderr!r}")
        if not snap_path.is_file():
            raise AssertionError(f"expected snapshot {snap_path} preserved after --keep-session stop")

        # Restart ws1 with --no-session -> does not restore alpha-work AND does not delete saved snapshot on stop.
        started_nosess = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "start", "--no-session"),
            "mux start --no-session ws1",
        )
        if not started_nosess.get("daemonId"):
            raise AssertionError(f"missing daemonId for --no-session start: {started_nosess}")
        stop_nosess = run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "stop", "--force")
        if stop_nosess.returncode != 0:
            raise AssertionError(f"mux stop --no-session ws1 failed: rc={stop_nosess.returncode} err={stop_nosess.stderr!r}")
        if not snap_path.is_file():
            raise AssertionError(f"expected pre-existing snapshot {snap_path} preserved when stopping a --no-session daemon")

        # Start ws1 normally again (restoring alpha-work), then explicit --kill-daemon clears snapshot, leaving ws2 running.
        started_again = parse_json_stdout(
            run_cli(binary, env, "mux", "--config", str(config), "--dir", str(ws1), "--json", "start"),
            "mux start ws1 restore after --no-session",
        )
        restored_id = started_again["daemonId"]
        stop1 = run_cli(binary, env, "--config", str(config), "--kill-daemon", "--force", str(ws1))
        if stop1.returncode != 0 or "Stopped Dodo daemon" not in stop1.stdout:
            raise AssertionError(f"--kill-daemon ws1 failed: rc={stop1.returncode} out={stop1.stdout!r} err={stop1.stderr!r}")
        if snap_path.exists():
            raise AssertionError(f"expected snapshot {snap_path} cleared after explicit --kill-daemon")

        listed_one = run_cli(binary, env, "--config", str(config), "--list-daemons")
        if restored_id in listed_one.stdout or id2 not in listed_one.stdout:
            raise AssertionError(f"expected only ws2 ({id2}) remaining:\n{listed_one.stdout}")

        # Kill all remaining daemons cleanly.
        stop_all = run_cli(binary, env, "--config", str(config), "--kill-all-daemons", "--force")
        if stop_all.returncode != 0:
            raise AssertionError(f"--kill-all-daemons failed: rc={stop_all.returncode} err={stop_all.stderr!r}")

        print(
            f"Isolated daemon smoke passed: blocked snapshot kept old daemon {old_id} alive, "
            f"restored writability restarted as {new_id} with workspace 'alpha-work', "
            f"--keep-session / --no-session protection, multi-project isolation, and explicit snapshot cleanup verified"
        )
    finally:
        try:
            run_cli(binary, env, "--config", str(config), "--kill-all-daemons", "--force")
        except Exception:
            pass
        shutil.rmtree(tmp_root, ignore_errors=True)


if __name__ == "__main__":
    main()
