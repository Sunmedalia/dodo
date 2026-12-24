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
   - type-aware Go AST + go/types anti-bypass checks (`go run ./cmd/archcheck`):
     - internal/tui prod code cannot call (*group.Store).*,
       (*core.WorkspaceManager).{GroupEngine,Backend,HideGroupSessions,HideGroupSession},
       or direct git/skills/tools/llm infra entrypoints (immune to import aliases;
       allows atomic.Pointer.Store / sync.Map.Store)
     - internal/cli prod code cannot declare package-level mutable
       runtimeHooks / activeBuild / runtimeMu or RuntimeHooks / BuildInfo globals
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
    "dodo/internal/textdiff",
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
    "dodo/internal/tui/clientapp",
    "dodo/internal/tui/md",
    "dodo/internal/tui/color",
    "dodo/internal/tui/fuzzy",
    "dodo/internal/tui/table",
    "dodo/internal/tui/composer",
}

NO_TERMINAL_TUI_SUBPKGS = {
    "dodo/internal/tui/tty",
    "dodo/internal/tui/attach",
    "dodo/internal/tui/clientapp",
}

PURE_STDLIB_PKGS = {
    "dodo/internal/core/events",
    "dodo/internal/appport",
    "dodo/internal/textdiff",
    "dodo/internal/group/proto",
}

NATIVE_AGENT_PREFIXES = (
    "dodo/internal/agent",
    "dodo/cmd/dodo-agent",
    "dodo/sdk/agent",
)

INDEPENDENT_CLIENT_PKGS = {
    "dodo/internal/client",
    "dodo/internal/tui/clientapp",
    "dodo/cmd/dodo-tui",
}

TRANSITIVE_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/core": (
        "dodo/internal/tui",
        "dodo/internal/cli",
        "dodo/internal/agent/harness",
        "dodo/internal/agent/runtime",
        "github.com/gdamore/tcell",
        "dodo/internal/clipboard",
    ),
    "dodo/cmd/dodo-server": (
        "dodo/internal/tui",
        "dodo/internal/clipboard",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/tui/clientapp": (
        "dodo/internal/core",
        "dodo/internal/agent",
        "dodo/internal/daemon",
        "dodo/internal/cli",
        "dodo/internal/terminal",
    ),
    "dodo/internal/agentbackend": (
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/agentport": (
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "dodo/internal/terminal",
        "dodo/internal/inbox",
        "dodo/internal/review",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/daemon": (
        "dodo/internal/tui",
        "dodo/internal/core",
        "dodo/internal/cli",
        "dodo/internal/terminal",
        "dodo/internal/inbox",
        "dodo/internal/group",
        "dodo/internal/orchestration",
        "dodo/internal/review",
        "dodo/internal/git",
        "dodo/internal/workspace",
        "dodo/internal/agent",
        "dodo/internal/clipboard",
        "modernc.org/sqlite",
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
        "modernc.org/sqlite",
        "github.com/creack/pty",
        "github.com/charmbracelet/ultraviolet",
        "github.com/charmbracelet/x/vt",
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
    "dodo/cmd/dodo-agent": (
        "dodo/internal/agent/harness",
    ),
    "dodo/sdk/agent": (
        "dodo/internal/agent/harness",
    ),
    "dodo/internal/cli": (
        "dodo/internal/agent/harness",
    ),
    "dodo/internal/tui": (
        "dodo/internal/agent/harness",
    ),
}

DIRECT_EXACT_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/cli": (
        "dodo/internal/terminal",
        "dodo/internal/group",
        "dodo/internal/orchestration",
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
    for base in ("cmd", "internal", "sdk"):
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
    # Enforce that core business files do not expand direct imports of daemon
    # transport DTOs; only the explicit boundary/RPC adapter allowlist may import daemon.
    core_daemon_allowlist = {
        "internal/core/appport_local.go",
        "internal/core/appport_local_domains.go",
        "internal/core/appport_local_layout.go",
        "internal/core/appport_local_review_tasks.go",
        "internal/core/appport_local_system.go",
        "internal/core/daemon_host.go",
        "internal/core/diagnostics.go",
        "internal/core/external_hook.go",
        "internal/core/external_hook_dispatch.go",
        "internal/core/group_dispatch.go",
        "internal/core/group_dispatch_run.go",
        "internal/core/group_rpc.go",
        "internal/core/group_terminal.go",
        "internal/core/inbox_rpc.go",
        "internal/core/mux_agent.go",
        "internal/core/mux_capture.go",
        "internal/core/mux_events.go",
        "internal/core/mux_exec.go",
        "internal/core/mux_ids.go",
        "internal/core/mux_layout_spec.go",
        "internal/core/mux_pane.go",
        "internal/core/mux_ports.go",
        "internal/core/mux_prompt.go",
        "internal/core/mux_ps.go",
        "internal/core/mux_review_rpc.go",
        "internal/core/mux_rpc.go",
        "internal/core/mux_scripts.go",
        "internal/core/mux_send.go",
        "internal/core/mux_session_rpc.go",
        "internal/core/mux_structured_rpc.go",
        "internal/core/mux_wait.go",
        "internal/core/mux_workspace.go",
        "internal/core/session_restore.go",
        "internal/core/session_snapshot.go",
    }
    core_dir = root / "internal" / "core"
    import_daemon_re = re.compile(
        r'(?m)^\s*(?:import\s+)?(?:[A-Za-z_][A-Za-z0-9_]*\s+|\.\s+|_\s+)?(?:"dodo/internal/daemon"|`dodo/internal/daemon`)\s*(?://.*)?$'
    )
    if core_dir.is_dir():
        for p in sorted(core_dir.glob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            rel = p.relative_to(root).as_posix()
            if import_daemon_re.search(p.read_text(encoding="utf-8")):
                if p.name.startswith("service_") or rel not in core_daemon_allowlist:
                    errors.append(f"boundary: core business file {rel} must not directly import dodo/internal/daemon")
    return errors, warnings


CORE_SUBPKGS_NO_CORE = {
    "dodo/internal/core/ports",
    "dodo/internal/core/session",
    "dodo/internal/core/muxrpc",
}

def check_anti_bypass(root: pathlib.Path) -> list[str]:
    proc = subprocess.run(
        ["go", "run", "./cmd/archcheck", "-root", str(root)],
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )
    if proc.returncode == 0:
        return []
    lines = [ln.strip() for ln in (proc.stderr or proc.stdout).splitlines() if ln.strip()]
    if not lines:
        return [f"archcheck failed with exit code {proc.returncode}"]
    return [f"anti-bypass: {ln}" for ln in lines]


def check_imports(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    proc = subprocess.run(
        ["go", "list", "-json", "./..."],
        cwd=root,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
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
            if path in PURE_STDLIB_PKGS:
                if dep.startswith("dodo/") or has_prefix(dep, "github.com/gdamore/tcell") or has_prefix(dep, "github.com/charmbracelet/ultraviolet") or has_prefix(dep, "github.com/charmbracelet/x/vt") or has_prefix(dep, "github.com/charmbracelet/x/ansi"):
                    errors.append(f"dep: pure package {path} must not transitively depend on {dep}")

            if any(has_prefix(path, pfx) for pfx in NATIVE_AGENT_PREFIXES):
                for forbid in (
                    "dodo/internal/core",
                    "dodo/internal/tui",
                    "dodo/internal/cli",
                    "dodo/internal/daemon",
                    "dodo/internal/inbox",
                    "dodo/internal/review",
                    "dodo/internal/terminal",
                    "github.com/creack/pty",
                    "github.com/charmbracelet/x/vt",
                    "github.com/charmbracelet/ultraviolet",
                    "github.com/charmbracelet/x/ansi",
                    "github.com/gdamore/tcell",
                    "modernc.org/sqlite",
                ):
                    if has_prefix(dep, forbid):
                        errors.append(f"dep: Native Agent package {path} must not transitively depend on {dep}")

            if any(has_prefix(path, pfx) for pfx in INDEPENDENT_CLIENT_PKGS):
                for forbid in (
                    "dodo/internal/core",
                    "dodo/internal/agent",
                    "dodo/internal/cli",
                    "dodo/internal/terminal",
                    "dodo/internal/inbox",
                    "dodo/internal/git",
                    "dodo/internal/review",
                    "dodo/internal/search",
                    "dodo/internal/orchestration",
                    "dodo/internal/group",
                    "dodo/internal/workspace",
                    "modernc.org/sqlite",
                ):
                    if has_prefix(dep, forbid):
                        errors.append(f"dep: independent client {path} must not transitively depend on {dep}")

            if path in CORE_SUBPKGS_NO_CORE:
                if dep == "dodo/internal/core" or any(has_prefix(dep, f) for f in (
                    "dodo/internal/tui",
                    "dodo/internal/cli",
                    "dodo/internal/terminal",
                    "dodo/internal/clipboard",
                    "github.com/gdamore/tcell",
                )):
                    errors.append(f"dep: core subpackage {path} must not transitively depend on {dep}")

            for owner_prefix, forbidden_list in TRANSITIVE_FORBIDDEN.items():
                if has_prefix(path, owner_prefix):
                    for forbid in forbidden_list:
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
            if any(has_prefix(path, pfx) for pfx in NATIVE_AGENT_PREFIXES):
                for forbid in (
                    "dodo/internal/core",
                    "dodo/internal/tui",
                    "dodo/internal/cli",
                    "dodo/internal/daemon",
                    "dodo/internal/inbox",
                    "dodo/internal/review",
                    "dodo/internal/terminal",
                    "github.com/gdamore/tcell",
                ):
                    if has_prefix(timp, forbid):
                        errors.append(f"test-import: Native Agent package {path} tests must not import {timp}")
            if has_prefix(path, "dodo/internal/agentbackend") and has_prefix(timp, "dodo/internal/core"):
                errors.append(f"test-import: backend adapter {path} tests must not import {timp}")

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
