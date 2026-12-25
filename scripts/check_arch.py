#!/usr/bin/env python3
"""Architecture guardrails for dodo.

Checks:
1. File-size ratchet for production Go files (cmd/, internal/, sdk/):
   - warn when > 750 lines
   - fail when > 800 lines (zero grandfathered files)
   - reject mechanical _partN.go filenames
2. Interface-size guardrail for production Go files (cmd/, internal/, sdk/)
   via Go AST (`go/parser` + `go/ast`):
   - reject any single interface declaring > 20 direct methods so fat
     uncomposed interfaces cannot return (composed facade interfaces that
     embed focused sub-interfaces remain allowed)
3. Direct `Imports`, transitive `Deps`, and selected `TestImports` boundary rules
   via `go list -json ./...`:
   - no package may import cview or cbind
   - internal/core: transitive Deps cannot include daemon, server, tui, cli,
     tcell, clipboard, agent/harness, or agent/runtime; direct Imports cannot
     include dodo/internal/daemon, dodo/internal/server, dodo/internal/acp,
     dodo/internal/agent (exact), agent/contract, agent/skills, agent/llm,
     agent/tools, atomicfile, search, ultraviolet, or image/color
   - internal/server: transitive Deps cannot include tui, cli, clipboard,
     agent/harness, agent/runtime, or tcell; direct Imports cannot include
     ultraviolet, image/color, agent/llm, or agent/tools
   - internal/daemon: transitive Deps cannot include tui, core, server, cli,
     terminal, clipboard, tcell, ultraviolet, x/vt, x/ansi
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
   - internal/core/{events,layout}: pure stdlib; cannot depend on any dodo/*
     internal package, tcell, ultraviolet, x/vt, or x/ansi
   - all 13 internal/core/* subpackages (events, layout, ports, session,
     inboxsvc, gitworkbench, termctrl, orchsvc, grouporch, groupctx,
     agentctrl, reviewctrl, hookctrl): strict DAG — cannot transitively
     depend on exact dodo/internal/core, dodo/internal/daemon,
     dodo/internal/server, tui, cli, clipboard, or tcell
   - non-terminal core subpackages + internal/server/muxrpc: cannot
     transitively depend on internal/terminal (or internal/core)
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
import tempfile

SOFT_LIMIT = 750
HARD_LIMIT = 800
MAX_INTERFACE_DIRECT_METHODS = 20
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
    "dodo/internal/core/layout",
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

PURE_UI_FRAMEWORK_PKGS = {
    "dodo/internal/ui/theme",
    "dodo/internal/ui/render",
    "dodo/internal/ui/runtime",
    "dodo/internal/ui/kit",
}

UI_PANES_PREFIX = "dodo/internal/ui/panes/"

TRANSITIVE_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/ui": (
        "dodo/internal/server",
        "dodo/internal/daemon",
        "dodo/internal/terminal",
        "dodo/internal/agent",
        "dodo/internal/group",
        "dodo/internal/inbox",
        "dodo/internal/orchestration",
        "dodo/internal/git",
        "dodo/internal/review",
        "dodo/internal/search",
        "dodo/internal/workspace",
        "dodo/internal/cli",
        "modernc.org/sqlite",
        "github.com/creack/pty",
        "github.com/charmbracelet/ultraviolet",
        "github.com/charmbracelet/x/vt",
        "dodo/internal/tui/clientapp",
        "dodo/internal/tui/attach",
    ),
    "dodo/internal/core": (
        "dodo/internal/daemon",
        "dodo/internal/server",
        "dodo/internal/tui",
        "dodo/internal/ui",
        "dodo/internal/cli",
        "dodo/internal/agent/harness",
        "dodo/internal/agent/runtime",
        "github.com/gdamore/tcell",
        "dodo/internal/clipboard",
    ),
    "dodo/internal/server": (
        "dodo/internal/tui",
        "dodo/internal/ui",
        "dodo/internal/cli",
        "dodo/internal/clipboard",
        "dodo/internal/agent/harness",
        "dodo/internal/agent/runtime",
        "github.com/gdamore/tcell",
    ),
    "dodo/cmd/dodo-server": (
        "dodo/internal/tui",
        "dodo/internal/ui",
        "dodo/internal/clipboard",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/tui/clientapp": (
        "dodo/internal/core",
        "dodo/internal/server",
        "dodo/internal/agent",
        "dodo/internal/daemon",
        "dodo/internal/cli",
        "dodo/internal/terminal",
    ),
    "dodo/internal/agentbackend": (
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/ui",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/agentport": (
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/ui",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "dodo/internal/terminal",
        "dodo/internal/inbox",
        "dodo/internal/review",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/daemon": (
        "dodo/internal/tui",
        "dodo/internal/ui",
        "dodo/internal/core",
        "dodo/internal/server",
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
        "dodo/internal/ui",
        "dodo/internal/core",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "dodo/internal/clipboard",
        "github.com/gdamore/tcell",
    ),
    "dodo/internal/cli": (
        "dodo/internal/core",
        "dodo/internal/tui",
        "dodo/internal/ui",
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
        "dodo/internal/ui",
        "dodo/internal/cli",
        "dodo/internal/daemon",
        "github.com/gdamore/tcell",
    ),
}

DIRECT_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/core": (
        "dodo/internal/daemon",
        "dodo/internal/server",
        "dodo/internal/acp",
        "dodo/internal/agent/contract",
        "dodo/internal/agent/skills",
        "dodo/internal/agent/llm",
        "dodo/internal/agent/tools",
        "dodo/internal/atomicfile",
        "dodo/internal/search",
        "github.com/charmbracelet/ultraviolet",
        "image/color",
    ),
    "dodo/internal/server": (
        "dodo/internal/agent/llm",
        "dodo/internal/agent/tools",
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
        "dodo/internal/agent/llm",
        "dodo/internal/agent/tools",
    ),
}

DIRECT_EXACT_FORBIDDEN: dict[str, tuple[str, ...]] = {
    "dodo/internal/core": (
        "dodo/internal/agent",
    ),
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
    return errors, warnings


_INTERFACE_CHECK_GO = r'''package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "usage: %s <root> <maxDirect>\n", os.Args[0])
		os.Exit(2)
	}
	root := os.Args[1]
	maxDirect, err := strconv.Atoi(os.Args[2])
	if err != nil || maxDirect <= 0 {
		fmt.Fprintf(os.Stderr, "invalid maxDirect: %q\n", os.Args[2])
		os.Exit(2)
	}

	fset := token.NewFileSet()
	var violations []string
	for _, base := range []string{"cmd", "internal", "sdk"} {
		baseDir := filepath.Join(root, base)
		if info, err := os.Stat(baseDir); err != nil || !info.IsDir() {
			continue
		}
		err := filepath.WalkDir(baseDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				rel = p
			}
			rel = filepath.ToSlash(rel)
			file, parseErr := parser.ParseFile(fset, p, nil, 0)
			if parseErr != nil {
				violations = append(violations, fmt.Sprintf("%s: failed to parse Go AST: %v", rel, parseErr))
				return nil
			}
			namedIfaces := make(map[*ast.InterfaceType]string)
			ast.Inspect(file, func(n ast.Node) bool {
				ts, ok := n.(*ast.TypeSpec)
				if !ok {
					return true
				}
				if it, ok := ts.Type.(*ast.InterfaceType); ok {
					namedIfaces[it] = ts.Name.Name
				}
				return true
			})
			ast.Inspect(file, func(n ast.Node) bool {
				it, ok := n.(*ast.InterfaceType)
				if !ok || it.Methods == nil {
					return true
				}
				direct := 0
				for _, field := range it.Methods.List {
					if len(field.Names) == 0 {
						continue
					}
					if _, isFunc := field.Type.(*ast.FuncType); isFunc {
						direct += len(field.Names)
					}
				}
				if direct > maxDirect {
					name := namedIfaces[it]
					if name == "" {
						name = "<anonymous>"
					}
					line := fset.Position(it.Pos()).Line
					violations = append(violations, fmt.Sprintf(
						"%s:%d: interface %s declares %d direct methods (limit %d; split into focused composable sub-interfaces)",
						rel, line, name, direct, maxDirect,
					))
				}
				return true
			})
			return nil
		})
		if err != nil {
			violations = append(violations, fmt.Sprintf("%s: walk error: %v", base, err))
		}
	}
	sort.Strings(violations)
	for _, v := range violations {
		fmt.Println(v)
	}
	if len(violations) > 0 {
		os.Exit(1)
	}
}
'''


def check_interface_sizes(root: pathlib.Path) -> list[str]:
    with tempfile.TemporaryDirectory(prefix="dodo-iface-check-") as td:
        script = pathlib.Path(td) / "check_ifaces.go"
        script.write_text(_INTERFACE_CHECK_GO, encoding="utf-8")
        proc = subprocess.run(
            ["go", "run", str(script), str(root), str(MAX_INTERFACE_DIRECT_METHODS)],
            cwd=root,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
    if proc.returncode == 0:
        return []
    lines = [ln.strip() for ln in (proc.stdout or proc.stderr).splitlines() if ln.strip()]
    if not lines:
        return [f"interface: check failed with exit code {proc.returncode}"]
    return [f"interface: {ln}" for ln in lines]


CORE_SUBPKGS_NO_CORE = {
    "dodo/internal/core/events",
    "dodo/internal/core/layout",
    "dodo/internal/core/ports",
    "dodo/internal/core/session",
    "dodo/internal/core/inboxsvc",
    "dodo/internal/core/gitworkbench",
    "dodo/internal/core/termctrl",
    "dodo/internal/core/orchsvc",
    "dodo/internal/core/grouporch",
    "dodo/internal/core/groupctx",
    "dodo/internal/core/agentctrl",
    "dodo/internal/core/reviewctrl",
    "dodo/internal/core/hookctrl",
}

CORE_SUBPKGS_NO_TERMINAL = {
    "dodo/internal/core/events",
    "dodo/internal/core/layout",
    "dodo/internal/core/ports",
    "dodo/internal/core/session",
    "dodo/internal/core/inboxsvc",
    "dodo/internal/core/gitworkbench",
    "dodo/internal/core/orchsvc",
    "dodo/internal/core/groupctx",
    "dodo/internal/core/agentctrl",
    "dodo/internal/core/reviewctrl",
    "dodo/internal/core/hookctrl",
    "dodo/internal/server/muxrpc",
}

SERVER_SUBPKGS_NO_CORE = {
    "dodo/internal/server/muxrpc",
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
                    "dodo/internal/server",
                    "dodo/internal/tui",
                    "dodo/internal/ui",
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
                    "dodo/internal/server",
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
                    if forbid == "dodo/internal/core" and dep == "dodo/internal/core/layout":
                        continue
                    if has_prefix(dep, forbid):
                        errors.append(f"dep: independent client {path} must not transitively depend on {dep}")

            if path in CORE_SUBPKGS_NO_CORE:
                if dep == "dodo/internal/core" or any(has_prefix(dep, f) for f in (
                    "dodo/internal/daemon",
                    "dodo/internal/server",
                    "dodo/internal/tui",
                    "dodo/internal/ui",
                    "dodo/internal/cli",
                    "dodo/internal/clipboard",
                    "github.com/gdamore/tcell",
                )):
                    errors.append(f"dep: core subpackage {path} must not transitively depend on {dep}")

            if path in SERVER_SUBPKGS_NO_CORE:
                if dep == "dodo/internal/core" or any(has_prefix(dep, f) for f in (
                    "dodo/internal/tui",
                    "dodo/internal/ui",
                    "dodo/internal/cli",
                    "dodo/internal/clipboard",
                    "github.com/gdamore/tcell",
                )):
                    errors.append(f"dep: server subpackage {path} must not transitively depend on {dep}")

            if path in CORE_SUBPKGS_NO_TERMINAL:
                if has_prefix(dep, "dodo/internal/terminal"):
                    errors.append(f"dep: non-terminal subpackage {path} must not transitively depend on {dep}")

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

            if has_prefix(path, "dodo/internal/ui"):
                if dep == "dodo/internal/core" or dep == "dodo/internal/tui":
                    errors.append(f"dep: next-gen UI package {path} must not transitively depend on {dep}")
                if dep.startswith("dodo/internal/core/") and dep != "dodo/internal/core/layout":
                    errors.append(f"dep: next-gen UI package {path} must not transitively depend on {dep}")

            if path in PURE_UI_FRAMEWORK_PKGS:
                if has_prefix(dep, "dodo/internal/appport"):
                    errors.append(f"dep: pure UI framework {path} must not transitively depend on {dep}")

            if path.startswith(UI_PANES_PREFIX):
                if dep.startswith(UI_PANES_PREFIX) and not has_prefix(dep, path):
                    errors.append(f"dep: UI pane {path} must not depend on sibling pane {dep}")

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
    iface_errors = check_interface_sizes(root)
    import_errors = check_imports(root)
    bypass_errors = check_anti_bypass(root)

    if size_warnings:
        print(f"arch warnings ({len(size_warnings)} files > {SOFT_LIMIT} lines):")
        for w in size_warnings:
            print(f"  WARN {w}")

    all_errors = size_errors + iface_errors + import_errors + bypass_errors
    if all_errors:
        print(f"arch check FAILED ({len(all_errors)} violation(s)):", file=sys.stderr)
        for e in all_errors:
            print(f"  FAIL {e}", file=sys.stderr)
        return 1

    print(
        f"arch check passed: 0 files > {HARD_LIMIT} lines, "
        f"{len(size_warnings)} warning(s) > {SOFT_LIMIT} lines, "
        f"0 oversized interfaces (> {MAX_INTERFACE_DIRECT_METHODS} direct methods), "
        "0 direct/transitive import-boundary or anti-bypass violations"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
