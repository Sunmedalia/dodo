package config

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

func agyEventEntry(ev, cmd string) map[string]any {
	if ev == "PreToolUse" || ev == "PostToolUse" {
		return map[string]any{
			"matcher": "*",
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmd,
				},
			},
		}
	}
	return map[string]any{
		"type":    "command",
		"command": cmd,
	}
}

func buildAGYHooksMap(binary string) map[string]any {
	cmd := DodoHookCommand(binary, "agy")
	dodoSpec := make(map[string]any, len(agyHookEvents))
	for _, ev := range agyHookEvents {
		dodoSpec[ev] = []any{agyEventEntry(ev, cmd)}
	}
	return map[string]any{
		"dodo": dodoSpec,
	}
}

func inspectAGYHookFile(path string, data []byte, content string, lookPathFn func(string) (string, error)) ExternalHookInspection {
	insp := ExternalHookInspection{
		Agent:  "agy",
		Path:   path,
		Exists: true,
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		if isDodoHookCmd(content, "agy") {
			insp.Installed = true
			insp.Issues = appendUniqueStr(insp.Issues, "hooks.json is not valid JSON")
			insp.NeedsRepair = true
		}
		return insp
	}
	names := make([]string, 0, len(root))
	for name := range root {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec, ok := root[name].(map[string]any)
		if !ok {
			continue
		}
		for _, ev := range orderedHookEventKeys(spec, "agy") {
			list, ok := spec[ev].([]any)
			if !ok {
				continue
			}
			for _, item := range list {
				cmds, _ := inspectHookEntryDodo(item, "agy")
				if len(cmds) > 0 {
					insp.Installed = true
					insp.Events = appendUniqueStr(insp.Events, ev)
					for _, c := range cmds {
						insp.Commands = appendUniqueStr(insp.Commands, c)
						if isStandaloneDodoHookCmd(c, "agy") {
							bin := ExtractShellCommandBinary(c)
							if !isBinaryResolvable(bin, lookPathFn) {
								insp.Issues = appendUniqueStr(insp.Issues, fmt.Sprintf("dodo binary %q not found in PATH", bin))
								insp.NeedsRepair = true
							}
						}
					}
				}
			}
		}
	}
	if !insp.Installed {
		return insp
	}
	foundSet := make(map[string]bool, len(insp.Events))
	for _, ev := range insp.Events {
		foundSet[ev] = true
	}
	for _, ev := range agyHookEvents {
		if !foundSet[ev] {
			insp.MissingEvents = append(insp.MissingEvents, ev)
		}
	}
	if len(insp.MissingEvents) > 0 {
		insp.Issues = appendUniqueStr(insp.Issues, "missing hook event(s): "+strings.Join(insp.MissingEvents, ", "))
		insp.NeedsRepair = true
	}
	return insp
}

func installAGYHookFile(path, binary string, dryRun bool) (InstallHookResult, error) {
	var out InstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		bin := strings.TrimSpace(binary)
		if bin == "" {
			bin = "dodo"
		}
		root := map[string]any{}
		var origRaw []byte
		if data, err := os.ReadFile(path); err == nil {
			origRaw = data
			parsed, perr := unmarshalHookJSONObject(path, data)
			if perr != nil {
				return fmt.Errorf("parse %s: %w", path, perr)
			}
			root = parsed
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var dodoSpec map[string]any
		if raw, exists := root["dodo"]; exists && raw != nil {
			m, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("parse %s: expected \"dodo\" hook entry to be a JSON object", path)
			}
			dodoSpec = m
		} else {
			dodoSpec = map[string]any{}
		}
		cmd := DodoHookCommand(bin, "agy")
		added := 0
		updated := 0
		var addedEvents []string
		var updatedEvents []string
		for _, ev := range agyHookEvents {
			var existing []any
			if rawEv, exists := dodoSpec[ev]; exists && rawEv != nil {
				list, ok := rawEv.([]any)
				if !ok {
					return fmt.Errorf("parse %s: expected dodo.%s to be a JSON array", path, ev)
				}
				existing = list
			}
			if hookListHasDodo(existing, "agy") {
				if upgraded, changed := upgradeStandardDodoHookList(existing, "agy", bin); changed {
					dodoSpec[ev] = upgraded
					updated++
					updatedEvents = append(updatedEvents, ev)
				}
				continue
			}
			dodoSpec[ev] = append(existing, agyEventEntry(ev, cmd))
			added++
			addedEvents = append(addedEvents, ev)
		}
		root["dodo"] = dodoSpec

		encoded, err := marshalHookRootPreservingJSONC(origRaw, root, "dodo")
		if err != nil {
			return err
		}
		res := InstallHookResult{
			Agent:            "agy",
			Path:             path,
			Binary:           bin,
			Added:            added,
			Updated:          updated,
			AddedEvents:      addedEvents,
			UpdatedEvents:    updatedEvents,
			AlreadyInstalled: added == 0 && updated == 0,
			Preview:          string(encoded),
		}
		out = res
		if dryRun || (added == 0 && updated == 0) {
			return nil
		}
		return writeHookFileAtomic(path, encoded, 0o600)
	})
	return out, err
}

func uninstallAGYHookFile(path string, dryRun bool) (UninstallHookResult, error) {
	var out UninstallHookResult
	err := withHookFileLock(path, dryRun, func() error {
		res, uerr := uninstallAGYHookFileLocked(path, dryRun)
		out = res
		return uerr
	})
	return out, err
}

func uninstallAGYHookFileLocked(path string, dryRun bool) (UninstallHookResult, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return UninstallHookResult{Agent: "agy", Path: path, NotFound: true, DryRun: dryRun}, nil
	}
	if err != nil {
		return UninstallHookResult{}, err
	}
	root, err := unmarshalHookJSONObject(path, data)
	if err != nil {
		return UninstallHookResult{}, fmt.Errorf("parse %s: %w", path, err)
	}
	names := make([]string, 0, len(root))
	for name := range root {
		names = append(names, name)
	}
	sort.Strings(names)

	removed := 0
	skippedCombined := 0
	var entries []RemovedHookEntry
	var removedEvents []string
	var touchedBlocks []string
	for _, name := range names {
		spec, ok := root[name].(map[string]any)
		if !ok {
			continue
		}
		blockRemoved := 0
		for _, ev := range orderedHookEventKeys(spec, "agy") {
			list, ok := spec[ev].([]any)
			if !ok {
				continue
			}
			var kept []any
			evRemoved := 0
			for _, item := range list {
				pruned, keep, removedCmds, combined := pruneDodoFromHookEntry(item, "agy")
				for _, cmd := range removedCmds {
					entries = append(entries, RemovedHookEntry{Event: ev, Command: cmd})
					removedEvents = appendUniqueStr(removedEvents, ev)
				}
				evRemoved += len(removedCmds)
				blockRemoved += len(removedCmds)
				removed += len(removedCmds)
				skippedCombined += combined
				if keep {
					kept = append(kept, pruned)
				}
			}
			if evRemoved == 0 {
				continue
			}
			if len(kept) == 0 {
				delete(spec, ev)
			} else {
				spec[ev] = kept
			}
		}
		if blockRemoved == 0 {
			continue
		}
		touchedBlocks = append(touchedBlocks, name)
		// Drop the named hook block ONLY if Dodo hooks were removed from it and no event arrays remain.
		hasAnyEvent := false
		for k, v := range spec {
			if k == "enabled" {
				continue
			}
			if v != nil {
				hasAnyEvent = true
				break
			}
		}
		if !hasAnyEvent {
			delete(root, name)
		} else {
			root[name] = spec
		}
	}
	if removed == 0 {
		if skippedCombined > 0 {
			return UninstallHookResult{Agent: "agy", Path: path, SkippedCombined: skippedCombined, DryRun: dryRun}, fmt.Errorf("%s uses a combined shell command containing Dodo hooks; please remove the Dodo hook part manually to preserve your other command(s)", path)
		}
		return UninstallHookResult{Agent: "agy", Path: path, DryRun: dryRun}, nil
	}
	res := UninstallHookResult{
		Agent:           "agy",
		Path:            path,
		Removed:         removed,
		RemovedEntries:  entries,
		RemovedEvents:   removedEvents,
		SkippedCombined: skippedCombined,
		PreservedUser:   len(root) > 0,
		DryRun:          dryRun,
	}
	if dryRun {
		return res, nil
	}
	encoded, err := marshalHookRootPreservingJSONC(data, root, touchedBlocks...)
	if err != nil {
		return UninstallHookResult{}, err
	}
	if err := writeHookFileAtomic(path, encoded, 0o600); err != nil {
		return UninstallHookResult{}, err
	}
	return res, nil
}
