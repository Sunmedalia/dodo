#!/usr/bin/env python3
"""Architecture guardrails for dodo.

Checks:
1. File-size ratchet for production Go files (cmd/, internal/):
   - warn when > 800 lines
   - fail when > 1000 lines (zero grandfathered files)
2. Package import boundary rules via `go list -json ./...`:
   - internal/config cannot import internal/terminal, internal/core, internal/tui
   - internal/core cannot import internal/tui, tcell, ultraviolet, image/color
   - no package may import cview or cbind
   - leaf packages (atomicfile, textutil, toolpath, acp, cmdguard) cannot import
     business/runtime packages (config, terminal, core, tui, daemon, group, inbox, workspace)
   - pure TUI subpackages (tui/{md,color,fuzzy,table,composer}) cannot import
     internal/tui or internal/core
"""

from __future__ import annotations

import json
import pathlib
import re
import subprocess
import sys

SOFT_LIMIT = 800
HARD_LIMIT = 1000
MECHANICAL_SPLIT_RE = re.compile(r"_part\d+\.go$")

BANNED_GLOBAL = (
    "codeberg.org/tslocum/cview",
    "codeberg.org/tslocum/cbind",
)

LEAF_PACKAGES = {
    "dodo/internal/atomicfile",
    "dodo/internal/textutil",
    "dodo/internal/toolpath",
    "dodo/internal/acp",
    "dodo/internal/cmdguard",
}

BUSINESS_PREFIXES = (
    "dodo/internal/config",
    "dodo/internal/terminal",
    "dodo/internal/core",
    "dodo/internal/tui",
    "dodo/internal/daemon",
    "dodo/internal/group",
    "dodo/internal/inbox",
    "dodo/internal/workspace",
)

PURE_TUI_SUBPKGS = {
    "dodo/internal/tui/md",
    "dodo/internal/tui/color",
    "dodo/internal/tui/fuzzy",
    "dodo/internal/tui/table",
    "dodo/internal/tui/composer",
}


def has_prefix(imp: str, prefix: str) -> bool:
    return imp == prefix or imp.startswith(prefix + "/")


def check_file_sizes(root: pathlib.Path) -> tuple[list[str], list[str]]:
    errors: list[str] = []
    warnings: list[str] = []
    for base in ("cmd", "internal"):
        base_dir = root / base
        if not base_dir.is_dir():
            continue
        for p in sorted(base_dir.rglob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            rel = p.relative_to(root).as_posix()
            if MECHANICAL_SPLIT_RE.search(p.name):
                errors.append(f"naming: {rel} uses mechanical _partN suffix; use a semantic filename")
            lines = p.read_text(encoding="utf-8").count("\n")
            if lines > HARD_LIMIT:
                errors.append(f"size: {rel} has {lines} lines (hard limit {HARD_LIMIT})")
            elif lines > SOFT_LIMIT:
                warnings.append(f"size: {rel} has {lines} lines (soft limit {SOFT_LIMIT})")
    return errors, warnings


def check_imports(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    proc = subprocess.run(
        ["go", "list", "-json", "./..."],
        cwd=root,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        return [f"go list failed: {proc.stderr.strip()}"]

    dec = json.JSONDecoder()
    idx = 0
    s = proc.stdout
    while idx < len(s):
        while idx < len(s) and s[idx].isspace():
            idx += 1
        if idx >= len(s):
            break
        pkg, idx = dec.raw_decode(s, idx)
        path = pkg.get("ImportPath", "")
        imports = pkg.get("Imports") or []

        for imp in imports:
            for banned in BANNED_GLOBAL:
                if has_prefix(imp, banned):
                    errors.append(f"import: {path} must not import banned dep {imp}")

            if path == "dodo/internal/config":
                for forbid in ("dodo/internal/terminal", "dodo/internal/core", "dodo/internal/tui"):
                    if has_prefix(imp, forbid):
                        errors.append(f"import: {path} must not import {imp}")

            if path == "dodo/internal/core":
                for forbid in (
                    "dodo/internal/tui",
                    "github.com/gdamore/tcell",
                    "github.com/charmbracelet/ultraviolet",
                    "image/color",
                ):
                    if has_prefix(imp, forbid):
                        errors.append(f"import: {path} must not import {imp}")

            if path in LEAF_PACKAGES:
                for forbid in BUSINESS_PREFIXES:
                    if has_prefix(imp, forbid):
                        errors.append(f"import: leaf package {path} must not import {imp}")

            if path in PURE_TUI_SUBPKGS:
                if imp == "dodo/internal/tui" or has_prefix(imp, "dodo/internal/core"):
                    errors.append(f"import: pure TUI package {path} must not import {imp}")

    return errors


def main() -> int:
    root = pathlib.Path(__file__).resolve().parent.parent
    size_errors, size_warnings = check_file_sizes(root)
    import_errors = check_imports(root)

    if size_warnings:
        print(f"arch warnings ({len(size_warnings)} files > {SOFT_LIMIT} lines):")
        for w in size_warnings:
            print(f"  WARN {w}")

    all_errors = size_errors + import_errors
    if all_errors:
        print(f"arch check FAILED ({len(all_errors)} violation(s)):", file=sys.stderr)
        for e in all_errors:
            print(f"  FAIL {e}", file=sys.stderr)
        return 1

    print(
        f"arch check passed: 0 files > {HARD_LIMIT} lines, "
        f"{len(size_warnings)} warning(s) > {SOFT_LIMIT} lines, "
        "0 import-boundary violations"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
