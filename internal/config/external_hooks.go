package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"dodo/internal/toolpath"
)

var hookFileMu sync.Mutex

const dodoHookCmdMarker = "hook emit --agent"

// ExternalHarnessStatus describes an external AI CLI harness detected on this
// machine along with its Dodo hook installation status.
type ExternalHarnessStatus struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Detected     bool     `json:"detected"`
	BinaryPath   string   `json:"binaryPath,omitempty"`
	ConfigDirHit bool     `json:"configDirHit,omitempty"`
	SupportsHook bool     `json:"supportsHook"`
	Hooked       bool     `json:"hooked"`
	NeedsRepair  bool     `json:"needsRepair,omitempty"`
	HookEvents   []string `json:"hookEvents,omitempty"`
	HookIssues   []string `json:"hookIssues,omitempty"`
	SettingsPath string   `json:"settingsPath,omitempty"`
	Scope        string   `json:"scope,omitempty"` // "user" | "project"
	Note         string   `json:"note,omitempty"`
}

// HarnessDetectOptions controls how installed external harnesses and their
// hook configuration files are probed.
type HarnessDetectOptions struct {
	ProjectDir string
	Project    bool
	ExtraPaths []string
	HomeDir    string
	LookPath   func(name string) (string, error)
}

// ExternalHookInspection reports detailed health and diagnostic state for
// Dodo-managed hooks installed in a harness's settings file.
type ExternalHookInspection struct {
	Agent         string   `json:"agent"`
	Path          string   `json:"path"`
	Exists        bool     `json:"exists"`
	Installed     bool     `json:"installed"`
	Events        []string `json:"events,omitempty"`
	Commands      []string `json:"commands,omitempty"`
	MissingEvents []string `json:"missingEvents,omitempty"`
	Issues        []string `json:"issues,omitempty"`
	NeedsRepair   bool     `json:"needsRepair,omitempty"`
}

// InstallHookResult summarizes the result of installing or upgrading Dodo
// hooks in an external harness's settings file.
type InstallHookResult struct {
	Agent            string
	Path             string
	Binary           string
	Added            int
	Updated          int
	AddedEvents      []string
	UpdatedEvents    []string
	AlreadyInstalled bool
	Preview          string
}

// RemovedHookEntry describes a single Dodo-managed hook entry removed (or
// planned for removal) from an external agent's configuration file.
type RemovedHookEntry struct {
	Event   string `json:"event"`
	Command string `json:"command"`
}

// UninstallHookResult summarizes the result of removing (or planning to remove)
// Dodo hooks from an external harness's settings file.
type UninstallHookResult struct {
	Agent           string             `json:"agent"`
	Path            string             `json:"path"`
	Removed         int                `json:"removed"`
	RemovedEntries  []RemovedHookEntry `json:"removedEntries,omitempty"`
	RemovedEvents   []string           `json:"removedEvents,omitempty"`
	SkippedCombined int                `json:"skippedCombined,omitempty"`
	PreservedUser   bool               `json:"preservedUser,omitempty"`
	NotFound        bool               `json:"notFound,omitempty"`
	DryRun          bool               `json:"dryRun,omitempty"`
}

type externalHarnessSpec struct {
	id           string
	displayName  string
	binaries     []string
	userDir      string // relative to home dir, e.g. ".claude"
	supportsHook bool
	note         string
}

var externalHarnessSpecs = []externalHarnessSpec{
	{
		id:           "claude",
		displayName:  "Claude",
		binaries:     []string{"claude", "claude-code"},
		userDir:      ".claude",
		supportsHook: true,
	},
	{
		id:           "gemini",
		displayName:  "Gemini",
		binaries:     []string{"gemini", "gemini-cli"},
		userDir:      ".gemini",
		supportsHook: true,
	},
	{
		id:           "codex",
		displayName:  "codex",
		binaries:     []string{"codex", "openai-codex"},
		userDir:      ".codex",
		supportsHook: true,
	},
	{
		id:           "cursor",
		displayName:  "Cursor Agent",
		binaries:     []string{"cursor-agent", "cursor"},
		userDir:      ".cursor",
		supportsHook: true,
	},
	{
		id:           "opencode",
		displayName:  "OpenCode",
		binaries:     []string{"opencode"},
		userDir:      filepath.Join(".config", "opencode"),
		supportsHook: true,
	},
	{
		id:           "pi",
		displayName:  "pi",
		binaries:     []string{"pi"},
		userDir:      filepath.Join(".pi", "agent"),
		supportsHook: true,
	},
	{
		id:           "agy",
		displayName:  "agy",
		binaries:     []string{"agy", "antigravity"},
		userDir:      filepath.Join(".gemini", "config"),
		supportsHook: true,
	},
	{
		id:          "goose",
		displayName: "Goose",
		binaries:    []string{"goose"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent goose",
	},
	{
		id:          "aider",
		displayName: "Aider",
		binaries:    []string{"aider", "aider-chat"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent aider",
	},
	{
		id:          "qwen",
		displayName: "Qwen Code",
		binaries:    []string{"qwen", "qwen-code"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent qwen",
	},
	{
		id:          "kimi",
		displayName: "Kimi",
		binaries:    []string{"kimi", "kimi-cli"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent kimi",
	},
	{
		id:          "cline",
		displayName: "Cline",
		binaries:    []string{"cline"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent cline",
	},
	{
		id:          "amp",
		displayName: "Amp",
		binaries:    []string{"amp"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent amp",
	},
	{
		id:          "kiro",
		displayName: "Kiro",
		binaries:    []string{"kiro-cli", "kiro"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent kiro",
	},
	{
		id:          "copilot",
		displayName: "copilot",
		binaries:    []string{"copilot"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent copilot",
	},
	{
		id:          "droid",
		displayName: "Factory Droid",
		binaries:    []string{"droid"},
		note:        "Run in Terminal pane; report status via dodo hook emit --agent droid",
	},
}

var claudeHookEvents = []string{
	"SessionStart",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"PostToolUseFailure",
	"PermissionRequest",
	"Notification",
	"Stop",
	"SessionEnd",
}

var geminiHookEvents = []string{
	"BeforeAgent",
	"BeforeTool",
	"AfterTool",
	"AfterAgent",
	"SessionEnd",
}

var codexHookEvents = []string{
	"SessionStart",
	"UserPromptSubmit",
	"PreToolUse",
	"PostToolUse",
	"Stop",
}

var agyHookEvents = []string{
	"SessionStart",
	"PreInvocation",
	"PreToolUse",
	"PostToolUse",
	"Stop",
}

var piHookEvents = []string{
	"session_start",
	"before_agent_start",
	"tool_call",
	"tool_execution_end",
	"ui_prompt_start",
	"agent_settled",
	"session_shutdown",
}

var opencodeHookEvents = []string{
	"tool.execute.before",
	"tool.execute.after",
	"session.idle",
	"session.error",
	"permission.asked",
	"file.edited",
}

// NormalizeHookAgentID canonicalizes an external harness ID that supports
// automatic Dodo hook installation.
func NormalizeHookAgentID(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude", "claude-code":
		return "claude", nil
	case "gemini", "gemini-cli":
		return "gemini", nil
	case "codex", "openai-codex":
		return "codex", nil
	case "cursor", "cursor-agent":
		return "cursor", nil
	case "agy", "antigravity":
		return "agy", nil
	case "pi", "pi-coding-agent":
		return "pi", nil
	case "opencode":
		return "opencode", nil
	default:
		return "", fmt.Errorf("unsupported agent %q (expected claude, gemini, codex, cursor, agy, pi, or opencode)", raw)
	}
}

// HookableHarnessIDs returns the ordered list of external harness IDs that
// support automatic Dodo hook installation.
func HookableHarnessIDs() []string {
	return []string{"claude", "gemini", "codex", "cursor", "opencode", "pi", "agy"}
}

// ExternalHookSettingsPath returns the settings file path for an external
// harness in either user scope or project scope.
func ExternalHookSettingsPath(agentID string, project bool, projectDir, homeDir string) (string, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return "", err
	}
	if project {
		base := strings.TrimSpace(projectDir)
		if base == "" {
			base, err = os.Getwd()
			if err != nil {
				return "", err
			}
		}
		switch id {
		case "claude":
			return filepath.Join(base, ".claude", "settings.local.json"), nil
		case "gemini":
			return filepath.Join(base, ".gemini", "settings.json"), nil
		case "codex":
			return filepath.Join(base, ".codex", "hooks.json"), nil
		case "cursor":
			return filepath.Join(base, ".cursor", "hooks.json"), nil
		case "agy":
			return filepath.Join(base, ".agents", "hooks.json"), nil
		case "pi":
			return filepath.Join(base, ".pi", "extensions", "dodo-hook.js"), nil
		case "opencode":
			return filepath.Join(base, ".opencode", "plugins", "dodo-hook.js"), nil
		}
	}
	home := strings.TrimSpace(homeDir)
	if home == "" {
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
	}
	switch id {
	case "claude":
		return filepath.Join(home, ".claude", "settings.json"), nil
	case "gemini":
		return filepath.Join(home, ".gemini", "settings.json"), nil
	case "codex":
		return filepath.Join(home, ".codex", "hooks.json"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "hooks.json"), nil
	case "agy":
		return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
	case "pi":
		return filepath.Join(home, ".pi", "agent", "extensions", "dodo-hook.js"), nil
	case "opencode":
		return filepath.Join(home, ".config", "opencode", "plugins", "dodo-hook.js"), nil
	default:
		return "", fmt.Errorf("unsupported agent %q", agentID)
	}
}

// LaunchableHarnesses merges user and workspace hooks, keeping only resolved
// direct executables (skipping Windows batch shims that ConPTY cannot spawn).
func LaunchableHarnesses(root string, extraPaths []string, resolver *toolpath.Resolver, detect func(HarnessDetectOptions) []ExternalHarnessStatus) []ExternalHarnessStatus {
	if detect == nil {
		detect = DetectExternalHarnesses
	}
	var lookPath func(string) (string, error)
	if resolver != nil {
		lookPath = func(bin string) (string, error) {
			res, err := resolver.Resolve(toolpath.ResolveRequest{
				Primary:       toolpath.Candidate{Command: bin},
				DisallowBatch: true,
			})
			if err != nil {
				return "", err
			}
			return res.Path, nil
		}
	}
	var result []ExternalHarnessStatus
	seen := make(map[string]bool)
	for _, project := range []bool{false, true} {
		if project && root == "" {
			continue
		}
		for _, h := range detect(HarnessDetectOptions{
			ProjectDir: root,
			Project:    project,
			ExtraPaths: extraPaths,
			LookPath:   lookPath,
		}) {
			if !h.Hooked || seen[h.ID] || !filepath.IsAbs(h.BinaryPath) {
				continue
			}
			if runtime.GOOS == "windows" && toolpath.IsWindowsBatch(h.BinaryPath) {
				continue
			}
			seen[h.ID] = true
			result = append(result, h)
		}
	}
	return result
}

// DetectExternalHarnesses probes the local machine for installed external AI
// CLI harnesses and checks whether Dodo hooks are installed for each hookable
// harness in the requested scope.
func DetectExternalHarnesses(opts HarnessDetectOptions) []ExternalHarnessStatus {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = func(bin string) (string, error) {
			if p, err := exec.LookPath(bin); err == nil && p != "" {
				return p, nil
			}
			for _, dir := range opts.ExtraPaths {
				dir = expandTildePath(strings.TrimSpace(dir))
				if dir == "" {
					continue
				}
				cand := filepath.Join(dir, bin)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					return cand, nil
				}
			}
			return "", exec.ErrNotFound
		}
	}
	scope := "user"
	if opts.Project {
		scope = "project"
	}

	var hookable []ExternalHarnessStatus
	var others []ExternalHarnessStatus
	for _, spec := range externalHarnessSpecs {
		st := ExternalHarnessStatus{
			ID:           spec.id,
			Name:         spec.displayName,
			SupportsHook: spec.supportsHook,
			Scope:        scope,
			Note:         spec.note,
		}
		for _, bin := range spec.binaries {
			if p, err := lookPath(bin); err == nil && p != "" {
				st.Detected = true
				st.BinaryPath = p
				break
			}
		}
		if home != "" && spec.userDir != "" {
			if info, err := os.Stat(filepath.Join(home, spec.userDir)); err == nil && info.IsDir() {
				st.ConfigDirHit = true
				if spec.supportsHook {
					st.Detected = true
				}
			}
		}
		if spec.supportsHook {
			if sp, err := ExternalHookSettingsPath(spec.id, opts.Project, opts.ProjectDir, home); err == nil {
				st.SettingsPath = sp
				insp := inspectExternalHookWithLookPath(spec.id, sp, lookPath)
				st.Hooked = insp.Installed
				st.NeedsRepair = insp.NeedsRepair
				st.HookEvents = insp.Events
				st.HookIssues = insp.Issues
			}
			hookable = append(hookable, st)
		} else if st.Detected {
			others = append(others, st)
		}
	}

	// Keep hookable harnesses at the top: hooked first, then detected, then not found.
	rank := func(s ExternalHarnessStatus) int {
		if s.Hooked {
			return 0
		}
		if s.Detected {
			return 1
		}
		return 2
	}
	sort.SliceStable(hookable, func(i, j int) bool {
		return rank(hookable[i]) < rank(hookable[j])
	})
	return append(hookable, others...)
}

// ResolveHookBinary keeps Pi installs portable. Managed panes supply
// DODO_CLI at runtime even when the installing executable is outside PATH.
func ResolveHookBinary(agent, explicit string) (string, bool) {
	if id, _ := NormalizeHookAgentID(agent); id == "pi" && strings.TrimSpace(explicit) == "" {
		_, ok := ResolveDodoBinary(piBinaryOverride())
		return "dodo", ok
	}
	return ResolveDodoBinary(explicit)
}

// Match the default Pi adapter's runtime lookup. A running Dodo daemon
// injects its own executable into managed panes via DODO_CLI.
func piBinaryOverride() string {
	if bin := os.Getenv("DODO_CLI"); bin != "" {
		return bin
	}
	return os.Getenv("DODO_BIN")
}

// ResolveDodoBinary keeps PATH-based installs portable across upgrades.
// Fall back to the running executable for installations outside PATH.
func ResolveDodoBinary(explicit string) (string, bool) {
	return resolveDodoBinaryWith(explicit, os.Executable, exec.LookPath)
}

func resolveDodoBinaryWith(explicit string, execPathFn func() (string, error), lookPathFn func(string) (string, error)) (string, bool) {
	if bin := strings.TrimSpace(explicit); bin != "" {
		return bin, isBinaryResolvable(bin, lookPathFn)
	}
	if lookPathFn != nil {
		if p, err := lookPathFn("dodo"); err == nil && strings.TrimSpace(p) != "" {
			return "dodo", true
		}
	}
	if execPathFn != nil {
		if exe, err := execPathFn(); err == nil && strings.TrimSpace(exe) != "" {
			if !isTransientGoBinary(exe) {
				if info, err := os.Stat(exe); err == nil && !info.IsDir() {
					return exe, true
				}
			}
		}
	}
	return "dodo", false
}

func isTransientGoBinary(path string) bool {
	clean := filepath.Clean(path)
	low := strings.ToLower(clean)
	base := strings.ToLower(filepath.Base(clean))
	if strings.Contains(low, "go-build") {
		return true
	}
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return true
	}
	if strings.HasPrefix(base, "___go_build_") {
		return true
	}
	return false
}

func isBinaryResolvable(bin string, lookPathFn func(string) (string, error)) bool {
	b := strings.TrimSpace(bin)
	if b == "" {
		return false
	}
	if strings.ContainsRune(b, '/') || (filepath.Separator != '/' && strings.ContainsRune(b, filepath.Separator)) {
		_, err := exec.LookPath(b)
		return err == nil
	}
	if lookPathFn == nil {
		lookPathFn = exec.LookPath
	}
	p, err := lookPathFn(b)
	return err == nil && strings.TrimSpace(p) != ""
}

// formatShellBinary quotes binary when needed so it is safe as the leading
// command word in POSIX sh / cmd invocations.
func formatShellBinary(binary string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	if strings.ContainsAny(bin, " \t'\"$&|;<>()\\`") {
		if strings.ContainsAny(bin, "`$") && !strings.ContainsRune(bin, '\'') {
			return "'" + bin + "'"
		}
		return fmt.Sprintf("%q", bin)
	}
	return bin
}

// DodoHookCommand formats the shell command that external agents invoke to emit
// hook events back to Dodo.
func DodoHookCommand(binary, agent string) string {
	return fmt.Sprintf("%s hook emit --agent %s", formatShellBinary(binary), agent)
}

// replaceShellCommandBinary replaces only the leading executable token of cmd
// with newBinary, preserving any user-supplied flags or arguments verbatim.
func replaceShellCommandBinary(cmd, newBinary string) string {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return cmd
	}
	wantBin := strings.TrimSpace(newBinary)
	if wantBin == "" {
		wantBin = "dodo"
	}
	if ExtractShellCommandBinary(trimmed) == wantBin {
		return cmd
	}
	return formatShellBinary(wantBin) + skipShellWord(trimmed)
}

// InstallExternalHook idempotently merges Dodo hooks into the target settings
// file for agentID, preserving existing user configuration and custom hooks.
func InstallExternalHook(agentID, path, binary string, dryRun bool) (InstallHookResult, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return InstallHookResult{}, err
	}
	switch id {
	case "codex":
		if isCodexTOMLPath(path) {
			return installCodexHookFile(path, binary, dryRun)
		}
		return installStandardJSONHookFile(path, "codex", binary, codexHookEvents, dryRun)
	case "cursor":
		return installCursorHookFile(path, binary, dryRun)
	case "agy":
		return installAGYHookFile(path, binary, dryRun)
	case "pi":
		return installManagedJSHookFile(path, "pi", binary, piHookEvents, buildPiHookExtension(binary), dryRun)
	case "opencode":
		return installManagedJSHookFile(path, "opencode", binary, opencodeHookEvents, buildOpenCodeHookPlugin(binary), dryRun)
	case "gemini":
		return installStandardJSONHookFile(path, "gemini", binary, geminiHookEvents, dryRun)
	default:
		return installStandardJSONHookFile(path, "claude", binary, claudeHookEvents, dryRun)
	}
}

// UninstallExternalHook removes only Dodo-managed hook entries from path while
// preserving all other settings and user-defined hooks.
func UninstallExternalHook(agentID, path string) (UninstallHookResult, error) {
	return UninstallExternalHookWithOptions(agentID, path, false)
}

// PlanUninstallExternalHook previews exactly which Dodo-managed hook entries
// would be removed from path without modifying disk.
func PlanUninstallExternalHook(agentID, path string) (UninstallHookResult, error) {
	return UninstallExternalHookWithOptions(agentID, path, true)
}

// UninstallExternalHookWithOptions removes (or previews removing when dryRun is
// true) only Dodo-managed hook entries from path while preserving all other
// settings and user-defined hooks.
func UninstallExternalHookWithOptions(agentID, path string, dryRun bool) (UninstallHookResult, error) {
	id, err := NormalizeHookAgentID(agentID)
	if err != nil {
		return UninstallHookResult{}, err
	}
	switch id {
	case "codex":
		if isCodexTOMLPath(path) {
			return uninstallCodexHookFile(path, dryRun)
		}
		return uninstallJSONHookFile(path, "codex", dryRun)
	case "agy":
		return uninstallAGYHookFile(path, dryRun)
	case "pi":
		return uninstallManagedJSHookFile(path, "pi", piHookEvents, dryRun)
	case "opencode":
		return uninstallManagedJSHookFile(path, "opencode", opencodeHookEvents, dryRun)
	default:
		return uninstallJSONHookFile(path, id, dryRun)
	}
}

const (
	codexNotifyCustom codexNotifyKind = iota
	codexNotifyStandaloneDodo
	codexNotifyCompositeDodo
)

// HarnessBinaries uses the same executable aliases and order as discovery.
func HarnessBinaries(agentID string) []string {
	for _, spec := range externalHarnessSpecs {
		if spec.id == agentID {
			return append([]string(nil), spec.binaries...)
		}
	}
	return nil
}
