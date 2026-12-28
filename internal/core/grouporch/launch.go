package grouporch

import (
	"context"
	"fmt"
	"slices"

	"dodo/internal/agentbackend/external"
	"dodo/internal/config"
)

// LaunchOpts holds the external CLI argv and environment mutated by
// ConfigureGroupLaunch and ApplyGroupBypass.
type LaunchOpts = external.InteractiveLaunchOpts

// GroupLaunchOptions describes per-session settings for a newly spawned agent.
// Existing panes keep the configuration of their running process.
func GroupLaunchOptions(agent string) (model bool, efforts []string) {
	return external.InteractiveLaunchOptions(agent)
}

// GroupEffortSupported reports whether level is a valid reasoning effort for agent.
// Codex can advertise additional levels per model in its local catalog.
// Only offer those levels when the selected model explicitly lists them.
func GroupEffortSupported(agent, level string) bool {
	return external.EffortSupported(agent, level)
}

func groupLaunchPrivilege(agent, mode string) string {
	if modes := config.GroupPrivilegeModes(agent); mode == "" && len(modes) > 0 {
		return modes[0]
	}
	return mode
}

func validateGroupPrivilege(agent, mode string) error {
	if mode != "" && !slices.Contains(config.GroupPrivilegeModes(agent), mode) {
		return fmt.Errorf("unsupported privilege mode %q for %s", mode, agent)
	}
	return nil
}

func groupLaunchArgs(agent, model, effort string) ([]string, error) {
	return external.BuildInteractiveArgs(agent, model, effort)
}

func droidGroupSettings(model, effort string) (string, error) {
	return external.CreateDroidSettingsFile(model, effort)
}

// ConfigureGroupLaunch mutates opts's argv and environment for agent/mode.
// A missing flag leaves a usable interactive pane and returns a visible warning.
func ConfigureGroupLaunch(ctx context.Context, opts *LaunchOpts, agent, mode, root, model string) string {
	return external.ConfigureInteractiveLaunch(ctx, opts, agent, mode, root, model)
}

// ApplyGroupBypass appends detected bypass flags for agent based on CLI help output.
func ApplyGroupBypass(opts *LaunchOpts, agent, root, help string) string {
	return external.ApplyBypassFlags(opts, agent, root, help)
}
