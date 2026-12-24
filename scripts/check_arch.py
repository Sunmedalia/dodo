#!/usr/bin/env python3
"""Architecture guardrails for dodo.

Checks:
1. File-size ratchet for production Go files (cmd/, internal/):
   - warn when > 800 lines
   - fail when > 1000 lines (zero grandfathered files)
   - reject mechanical _partN.go filenames
2. Direct `Imports`, transitive `Deps`, and selected `TestImports` boundary rules
   via `go list -json ./...`:
   - no package may import cview or cbind
   - internal/core: transitive Deps cannot include tui, cli, tcell, clipboard;
     direct Imports cannot include ultraviolet or image/color
   - internal/daemon: transitive Deps cannot include tui, core, cli, terminal,
     clipboard, tcell, ultraviolet, x/vt, x/ansi
   - internal/terminal: transitive Deps cannot include tui, core, cli, daemon,
     clipboard, tcell
   - internal/cli: transitive Deps cannot include core, tui, clipboard, tcell;
     direct Imports cannot include exact internal/terminal (shellinit is allowed);
     TestImports/XTestImports cannot include core or tui
   - internal/config: transitive Deps cannot include terminal, core, tui, cli,
     daemon, tcell
   - leaf packages (atomicfile, textutil, toolpath, acp, cmdguard,
     terminal/shellinit): transitive Deps cannot include business/runtime
     packages or tcell
   - pure/isolated TUI subpackages (tui/{tty,attach,md,color,fuzzy,table,composer}):
     transitive Deps cannot include parent internal/tui, internal/core, or internal/cli;
     tui/{tty,attach} also cannot transitively depend on internal/terminal
   - internal/core/events: pure stdlib; cannot depend on any dodo/* internal
     package, tcell, ultraviolet, x/vt, or x/ansi
   - internal/core/{ports,session,muxrpc}: cannot transitively depend on exact
     dodo/internal/core, tui, cli, terminal, clipboard, or tcell
   - anti-bypass source checks:
     - internal/tui prod code cannot call .GroupEngine(, .Backend(,
       gitservice.SnapshotWorktreeChanges(, skills.Discover(,
       tools.DiscoverWorkspaceMCP(, or llm.FetchModels(
     - internal/cli prod code cannot declare package-level mutable
       runtimeHooks / activeBuild / runtimeMu globals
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
    "dodo/internal/terminal/shellinit",
}

BUSINESS_PREFIXES = (
    "dodo/internal/config",
    "dodo/internal/terminal",
    "dodo/internal/core",
    "dodo/internal/tui",
    "dodo/internal/cli",
    "dodo/internal/daemon",
    "dodo/internal/group",
    "dodo/internal/inbox",
    "dodo/internal/workspace",
    "dodo/internal/agent",
    "dodo/internal/git",
    "dodo/internal/search",
    "dodo/internal/orchestration",
)

PURE_TUI_SUBPKGS = {
    "dodo/internal/tui/tty",
    "dodo/internal/tui/attach",
    "dodo/internal/tui/md",
    "dodo/internal/tui/color",
    "dodo/internal/tui/fuzzy",
    "dodo/internal/tui/table",
    "dodo/internal/tui/composer",
}

NO_TERMINAL_TUI_SUBPKGS = {
    "dodo/internal/tui/tty",
    "dodo/internal/tui/attach",
}

TRANSITIVE_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/core": (
        "dodo/internal/tui",
        "dodo/internal/cli",
        "github.com/gdamore/tcell",
        "dodo/internal/clipboard",
    ),
    "dodo/internal/daemon": (
        "dodo/internal/tui",
        "dodo/internal/core",
        "dodo/internal/cli",
        "dodo/internal/terminal",
        "dodo/internal/clipboard",
        "github.com/gdamore/tcell",
        "github.com/charmbracelet/ultraviolet",
        "github.com/charmbracelet/x/vt",
        "github.com/charmbracelet/x/ansi",
    ),
    "dodo/internal/terminal": (
        "dodo/internal/tui",
        "dodo/internal/core",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "dodo/internal/clipboard",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/cli": (
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/clipboard",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/config": (
        "dodo/internal/terminal",
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "github.com/gdamore/tcell",
    ),
}

DIRECT_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/core": (
        "github.com/charmbracelet/ultraviolet",
        "image/color",
    ),
}

DIRECT_EXACT_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/cli": (
        "dodo/internal/terminal",
    ),
}

TEST_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/cli": (
        "dodo/internal/core",
        "dodo/internal/tui",
    ),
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


CORE_SUBPKGS_NO_CORE = {
    "dodo/internal/core/ports",
    "dodo/internal/core/session",
    "dodo/internal/core/muxrpc",
}

TUI_FORBIDDEN_BYPASSES = (
    ".GroupEngine(",
    ".Backend(",
    "gitservice.SnapshotWorktreeChanges(",
    "skills.Discover(",
    "tools.DiscoverWorkspaceMCP(",
    "llm.FetchModels(",
)

CLI_GLOBAL_RE = re.compile(r"^var\s+(?:runtimeHooks|activeBuild|runtimeMu)\b")
CLI_GLOBAL_BLOCK_ENTRY_RE = re.compile(r"^\s*(?:runtimeHooks|activeBuild|runtimeMu)\b")


def check_anti_bypass(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    tui_dir = root / "internal" / "tui"
    if tui_dir.is_dir():
        for p in sorted(tui_dir.glob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            rel = p.relative_to(root).as_posix()
            for lineno, line in enumerate(p.read_text(encoding="utf-8").splitlines(), 1):
                stripped = line.lstrip()
                if stripped.startswith("//"):
                    continue
                for needle in TUI_FORBIDDEN_BYPASSES:
                    if needle in line:
                        errors.append(f"anti-bypass: {rel}:{lineno} contains forbidden bypass {needle}")

    cli_dir = root / "internal" / "cli"
    if cli_dir.is_dir():
        for p in sorted(cli_dir.glob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            rel = p.relative_to(root).as_posix()
            in_var_block = False
            for lineno, line in enumerate(p.read_text(encoding="utf-8").splitlines(), 1):
                stripped = line.strip()
                if stripped.startswith("//"):
                    continue
                if stripped.startswith("var ("):
                    in_var_block = True
                    continue
                if in_var_block and stripped == ")":
                    in_var_block = False
                    continue
                if CLI_GLOBAL_RE.match(line) or (in_var_block and CLI_GLOBAL_BLOCK_ENTRY_RE.match(line)):
                    errors.append(f"anti-bypass: {rel}:{lineno} declares forbidden package-level global: {stripped}")
    return errors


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
        deps = pkg.get("Deps") or []
        test_imports = (pkg.get("TestImports") or []) + (pkg.get("XTestImports") or [])

        # Direct import rules
        for imp in imports:
            for banned in BANNED_GLOBAL:
                if has_prefix(imp, banned):
                    errors.append(f"import: {path} must not import banned dep {imp}")
            for forbid in DIRECT_FORBIDDEN.get(path, ()):
                if has_prefix(imp, forbid):
                    errors.append(f"import: {path} must not directly import {imp}")
            if imp in DIRECT_EXACT_FORBIDDEN.get(path, ()):
                errors.append(f"import: {path} must not directly import {imp}")

        # Transitive dependency rules
        for dep in deps:
            if dep == path:
                continue
            if path == "dodo/internal/core/events":
                if dep.startswith("dodo/") or has_prefix(dep, "github.com/gdamore/tcell") or has_prefix(dep, "github.com/charmbracelet/ultraviolet") or has_prefix(dep, "github.com/charmbracelet/x/vt") or has_prefix(dep, "github.com/charmbracelet/x/ansi"):
                    errors.append(f"dep: pure package {path} must not transitively depend on {dep}")

            if path in CORE_SUBPKGS_NO_CORE:
                if dep == "dodo/internal/core" or any(has_prefix(dep, f) for f in (
                    "dodo/internal/tui",
                    "dodo/internal/cli",
                    "dodo/internal/terminal",
                    "dodo/internal/clipboard",
                    "github.com/gdamore/tcell",
                )):
                    errors.append(f"dep: core subpackage {path} must not transitively depend on {dep}")

            for forbid in TRANSITIVE_FORBIDDEN.get(path, ()):
                if has_prefix(dep, forbid):
                    errors.append(f"dep: {path} must not transitively depend on {dep}")

            if path in LEAF_PACKAGES:
                if has_prefix(dep, "github.com/gdamore/tcell"):
                    errors.append(f"dep: leaf package {path} must not transitively depend on {dep}")
                for forbid in BUSINESS_PREFIXES:
                    # Avoid false-positive for dodo/internal/terminal/shellinit against dodo/internal/terminal prefix.
                    if forbid == "dodo/internal/terminal" and path.startswith("dodo/internal/terminal/"):
                        if dep == forbid:
                            errors.append(f"dep: leaf package {path} must not transitively depend on {dep}")
                        continue
                    # Pre-existing: internal/cmdguard uses internal/git for repo guard helpers.
                    if path == "dodo/internal/cmdguard" and forbid == "dodo/internal/git":
                        continue
                    if has_prefix(dep, forbid):
                        errors.append(f"dep: leaf package {path} must not transitively depend on {dep}")

            if path in PURE_TUI_SUBPKGS:
                if dep == "dodo/internal/tui" or has_prefix(dep, "dodo/internal/core") or has_prefix(dep, "dodo/internal/cli"):
                    errors.append(f"dep: TUI subpackage {path} must not transitively depend on {dep}")

            if path in NO_TERMINAL_TUI_SUBPKGS:
                if has_prefix(dep, "dodo/internal/terminal"):
                    errors.append(f"dep: TUI subpackage {path} must not transitively depend on {dep}")

        # Test import rules
        for timp in test_imports:
            for forbid in TEST_FORBIDDEN.get(path, ()):
                if has_prefix(timp, forbid):
                    errors.append(f"test-import: {path} tests must not import {timp}")

    return errors


def main() -> int:
    root = pathlib.Path(__file__).resolve().parent.parent
    size_errors, size_warnings = check_file_sizes(root)
    import_errors = check_imports(root)
    bypass_errors = check_anti_bypass(root)

    if size_warnings:
        print(f"arch warnings ({len(size_warnings)} files > {SOFT_LIMIT} lines):")
        for w in size_warnings:
            print(f"  WARN {w}")

    all_errors = size_errors + import_errors + bypass_errors
    if all_errors:
        print(f"arch check FAILED ({len(all_errors)} violation(s)):", file=sys.stderr)
        for e in all_errors:
            print(f"  FAIL {e}", file=sys.stderr)
        return 1

    print(
        f"arch check passed: 0 files > {HARD_LIMIT} lines, "
        f"{len(size_warnings)} warning(s) > {SOFT_LIMIT} lines, "
        "0 direct/transitive import-boundary or anti-bypass violations"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
