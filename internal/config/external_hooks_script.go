package config

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/atomicfile"
	"dodo/internal/filelock"
)

//go:embed hooks_assets/pi_hook.js
var piHookTemplate string

//go:embed hooks_assets/opencode_hook.js
var openCodeHookTemplate string

func managedJSMarker(agent string) string {
	return "// dodo-managed-hook: " + agent
}

func isManagedJSHookContent(agent, content string) bool {
	return strings.Contains(content, managedJSMarker(agent))
}

func extractManagedJSCommand(agent, content string) string {
	const prefix = "// dodo-hook-command:"
	for _, ln := range strings.Split(content, "\n") {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trim, prefix))
		}
	}
	return DodoHookCommand("dodo", agent)
}

func buildPiHookExtension(binary string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	binJSON, _ := json.Marshal(bin)
	cmd := DodoHookCommand(bin, "pi")
	return strings.NewReplacer(
		"__DODO_MARKER__", managedJSMarker("pi"),
		"__DODO_CMD__", cmd,
		"__DODO_BIN_JSON__", string(binJSON),
	).Replace(piHookTemplate)
}

func buildOpenCodeHookPlugin(binary string) string {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	binJSON, _ := json.Marshal(bin)
	cmd := DodoHookCommand(bin, "opencode")
	return strings.NewReplacer(
		"__DODO_MARKER__", managedJSMarker("opencode"),
		"__DODO_CMD__", cmd,
		"__DODO_BIN_JSON__", string(binJSON),
	).Replace(openCodeHookTemplate)
}

func inspectManagedJSHookFile(agent, path, content string, lookPathFn func(string) (string, error)) ExternalHookInspection {
	insp := ExternalHookInspection{
		Agent:  agent,
		Path:   path,
		Exists: true,
	}
	if !isManagedJSHookContent(agent, content) {
		return insp
	}
	insp.Installed = true
	insp.Events = append([]string(nil), expectedHookEvents(agent)...)
	if agent == "pi" && (!strings.Contains(content, "--for-pane") || !strings.Contains(content, "piPolicyChecked")) {
		insp.NeedsRepair = true
		insp.Issues = append(insp.Issues, "Pi extension is outdated; run dodo hook install pi")
	}
	cmd := extractManagedJSCommand(agent, content)
	if cmd != "" {
		bin := ExtractShellCommandBinary(cmd)
		if agent == "pi" && bin == "dodo" && strings.Contains(content, "process.env.DODO_CLI") {
			if override := piBinaryOverride(); override != "" {
				bin = override
			} else if !isBinaryResolvable(bin, lookPathFn) {
				bin, _ = ResolveDodoBinary("")
			}
			cmd = DodoHookCommand(bin, agent)
		}
		insp.Commands = []string{cmd}
		if !isBinaryResolvable(bin, lookPathFn) {
			insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", bin))
			insp.NeedsRepair = true
		}
	}
	return insp
}

func installManagedJSHookFile(path, agent, binary string, events []string, content string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, ierr := installManagedJSHookFileLocked(path, agent, binary, events, content, dryRun)
		out = res
		return ierr
	})
	return out, err
}

func installManagedJSHookFileLocked(path, agent, binary string, events []string, content string, dryRun bool) (InstallHookResult, error) {
	bin := strings.TrimSpace(binary)
	if bin == "" {
		bin = "dodo"
	}
	var existing string
	existed := false
	if data, err := os.ReadFile(path); err == nil {
		existed = true
		existing = string(data)
		if !isManagedJSHookContent(agent, existing) {
			return InstallHookResult{}, fmt.Errorf("%s already exists and is not managed by Dodo; refusing to overwrite", path)
		}
		if existing == content {
			return InstallHookResult{
				Agent:            agent,
				Path:             path,
				Binary:           bin,
				AlreadyInstalled: true,
				Preview:          content,
			}, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return InstallHookResult{}, err
	}

	res := InstallHookResult{
		Agent:   agent,
		Path:    path,
		Binary:  bin,
		Preview: content,
	}
	if existed {
		res.Updated = len(events)
		res.UpdatedEvents = append([]string(nil), events...)
	} else {
		res.Added = len(events)
		res.AddedEvents = append([]string(nil), events...)
	}
	if dryRun {
		return res, nil
	}
	if err := writeHookFileAtomic(path, []byte(content), 0o600); err != nil {
		return InstallHookResult{}, err
	}
	return res, nil
}

func uninstallManagedJSHookFile(path, agent string, events []string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallManagedJSHookFileLocked(path, agent, events, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallManagedJSHookFileLocked(path, agent string, events []string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: agent, Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	content := string(data)
	if !isManagedJSHookContent(agent, content) {
		return UninstallHookResult{Agent: agent, Path: path, DryRun: dryRun}, fmt.Errorf("%s is not a Dodo-managed %s hook file; refusing to delete", path, agent)
	}
	cmd := extractManagedJSCommand(agent, content)
	entries := make([]RemovedHookEntry, 0, len(events))
	for _, ev := range events {
		entries = append(entries, RemovedHookEntry{
			Event:   ev,
			Command: cmd,
		})
	}
	res := UninstallHookResult{
		Agent:          agent,
		Path:           path,
		Removed:        len(entries),
		RemovedEntries: entries,
		RemovedEvents:  append([]string(nil), events...),
		PreservedUser:  false,
		DryRun:         dryRun,
	}
	if dryRun {
		return res, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{}, err
	}
	return res, nil
}

func withHookFileLock(path string, dryRun bool, fn func() error) error {
	if dryRun || strings.TrimSpace(path) == "" {
		return fn()
	}
	hookFileMu.Lock()
	defer hookFileMu.Unlock()
	unlock, err := filelock.Acquire(path)
	if err != nil {
		return fmt.Errorf("lock hook file %s: %w", path, err)
	}
	defer unlock()
	return fn()
}

func unmarshalHookJSONObject(path string, data []byte) (map[string]any, error) {
	clean := StripJSONC(data)
	if len(bytes.TrimSpace(clean)) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(clean))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, FormatJSONError(path, data, err)
	}
	if len(bytes.TrimSpace(clean[dec.InputOffset():])) != 0 {
		return nil, fmt.Errorf("unexpected trailing data in %s", path)
	}
	if raw == nil {
		return map[string]any{}, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected top-level JSON object")
	}
	return obj, nil
}

func marshalHookJSON(v any) ([]byte, error) {
	data, err := MarshalJSONClean(v)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func marshalHookRootPreservingJSONC(origRaw []byte, root map[string]any, touchedKeys ...string) ([]byte, error) {
	if len(origRaw) > 0 && HasJSONCFeatures(origRaw) && len(touchedKeys) > 0 {
		ops := make([]JSONCPatch, 0, len(touchedKeys))
		for _, k := range touchedKeys {
			if val, exists := root[k]; exists {
				ops = append(ops, JSONCPatch{Path: []string{k}, Value: val})
			} else {
				ops = append(ops, JSONCPatch{Path: []string{k}, Delete: true})
			}
		}
		if patched, err := PatchJSONC(origRaw, ops); err == nil {
			return patched, nil
		}
	}
	return marshalHookJSON(root)
}

func expandTildePath(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return h
		}
		return p
	}
	if strings.HasPrefix(p, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(p, `~\`)) {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func writeHookFileAtomic(path string, data []byte, defaultPerm os.FileMode) error {
	target := filelock.ResolveTarget(path)
	perm := defaultPerm
	if perm == 0 {
		perm = 0o600
	}
	if info, err := os.Stat(target); err == nil {
		perm = info.Mode().Perm()
	}
	return atomicfile.WriteFile(target, data, perm)
}
