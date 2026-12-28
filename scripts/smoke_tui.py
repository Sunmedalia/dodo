#!/usr/bin/env python3
"""Exercise the current Settings and theme pickers in an isolated foreground PTY."""
import errno
import fcntl
import json
import os
from pathlib import Path
import pty
import select
import struct
import subprocess
import sys
import tempfile
import termios
import time

from ansi_screen import Screen


def main():
    binary = str(Path(sys.argv[1] if len(sys.argv) > 1 else "./dodo").resolve())
    with tempfile.TemporaryDirectory(prefix="dodo-smoke-") as workspace:
        config = Path(workspace) / "config.json"
        original = {"name": "nightfox", "dark": "nord", "light": "dodo-paper"}
        config.write_text(json.dumps({"theme": original, "shell": "/bin/sh",
                                      "keybindings": {"f9": "app.settings"}}), encoding="utf-8")
        env = dict(os.environ, HOME=workspace, XDG_CONFIG_HOME=workspace,
                   TERM="xterm-256color", COLORTERM="truecolor", NO_COLOR="",
                   LANG="en_US.UTF-8", LC_ALL="en_US.UTF-8", TCELL_TRUECOLOR="enable",
                   TCELL_KEYBOARD_PROTOCOL="legacy", TCELL_NEGOTIATE="disable")
        env.pop("DODO_USER_NAME", None)
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 36, 120, 0, 0))
        proc = subprocess.Popen([binary, "--no-daemon", "--config", str(config), workspace],
                                stdin=slave, stdout=slave, stderr=slave, cwd=workspace,
                                env=env, start_new_session=True,
                                preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0))
        os.close(slave)
        screen = Screen()

        def send(keys):
            os.write(master, keys)

        def wait_for(predicate, description):
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                if predicate():
                    return
                if proc.poll() is not None:
                    break
                if select.select([master], [], [], .05)[0]:
                    try:
                        screen.feed(os.read(master, 65536))
                    except OSError as exc:
                        if exc.errno != errno.EIO:
                            raise
                        proc.wait(timeout=2)
                        break
            if predicate():
                return
            raise AssertionError(f"Waiting for {description}\n{screen.text}")

        def expect(*labels):
            wait_for(lambda: all(s in screen.text for s in labels), labels)

        try:
            expect("Welcome to Dodo")
            send(b"\r")
            wait_for(lambda: "Welcome to Dodo" not in screen.text and
                     json.loads(config.read_text()).get("userName") == "human", "default display name")
            expect("1:Term", "Spaces")
            # Open Settings via F9 custom keybinding.
            send(b"\x1b[20~")
            expect("Settings", "General", "Themes", "Hooks", "Bot")
            # Jump to section 7 (Bot) and verify Bot settings render.
            send(b"7")
            expect("Bot Enabled", "Protocol Kind", "Model", "Max Tool Steps")
            # Open Dodo Bot overlay via ^B b and close with Esc.
            send(b"\x02b")
            expect("Dodo Bot is not configured yet")
            send(b"\x1b")
            wait_for(lambda: "Dodo Bot is not configured yet" not in screen.text, "close Bot overlay")
            # Jump to section 3 (Themes) and open Command Palette via ^B : to switch theme.
            send(b"3")
            expect("Theme Picker", "Auto Light")
            send(b"\x02:")
            expect("Command Palette")
            send(b"switch theme")
            expect("Switch Theme")
            send(b"\r")
            expect("Switch Theme (Live Preview)", "* Nightfox")
            send(b"dodo frost")
            expect("Dodo Frost")
            send(b"\r")
            wait_for(lambda: json.loads(config.read_text())["theme"]["name"] == "dodo-frost", "Frost saved")
            saved = json.loads(config.read_text())
            if saved["theme"] != dict(original, name="dodo-frost") or saved["shell"] != "/bin/sh":
                raise AssertionError(f"Switching themes changed unrelated settings: {saved}")
            # Quit cleanly via ^B Q -> confirm Quit.
            send(b"\x02Q")
            expect("Quit")
            send(b"\r")
            wait_for(lambda: proc.poll() is not None, "clean exit")
            if proc.returncode != 0:
                raise AssertionError(f"Workbench failed to quit cleanly (rc={proc.returncode})")
            print("PTY smoke passed: first-run name, default terminal, Settings->Bot, Bot overlay, theme switch, quit")
        finally:
            os.close(master)
            if proc.poll() is None:
                proc.kill()
            proc.wait(timeout=5)


if __name__ == "__main__":
    main()
