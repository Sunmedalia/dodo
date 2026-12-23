package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"dodo/internal/agent/llm"
)

const webDisabledDirective = "Native web access is disabled. Do not use external tools or shell commands to work around this setting. Use local sources only unless the user explicitly requests an external integration."

// applyWebPolicyImmutable returns system sections and tool specs enforcing web
// access policy without mutating either input slice's backing array.
func applyWebPolicyImmutable(sections []llm.SystemSection, specs []llm.ToolSpec, webEnabled bool) ([]llm.SystemSection, []llm.ToolSpec) {
	if webEnabled {
		return sections, specs
	}
	nextSections := make([]llm.SystemSection, len(sections)+1)
	copy(nextSections, sections)
	nextSections[len(sections)] = llm.SystemSection{Text: webDisabledDirective}

	hasWebTool := false
	for _, spec := range specs {
		if spec.Name == "web_search" || spec.Name == "web_fetch" {
			hasWebTool = true
			break
		}
	}
	if !hasWebTool {
		return nextSections, specs
	}
	nextSpecs := make([]llm.ToolSpec, 0, len(specs))
	for _, spec := range specs {
		if spec.Name == "web_search" || spec.Name == "web_fetch" {
			continue
		}
		nextSpecs = append(nextSpecs, spec)
	}
	return nextSections, nextSpecs[:len(nextSpecs):len(nextSpecs)]
}

type promptPrefixKey struct {
	mode          string
	autoVerify    string
	webEnabled    bool
	supportsTools bool
	registryVer   uint64
	pmInstr       string
	pmSkills      string
	repoMap       string
	staticExt     string
	goalDirective string
	loopDirective string
}

// promptPrefixCache caches the immutable system sections, tool specs, and
// precomputed prefix token estimate for one turn loop.
type promptPrefixCache struct {
	valid        bool
	key          promptPrefixKey
	sysSections  []llm.SystemSection
	toolSpecs    []llm.ToolSpec
	prefixTokens int
}

func (c *promptPrefixCache) resolve(
	s *Session,
	mode string,
	autoVerify string,
	webEnabled bool,
	supportsTools bool,
	overlay RunOverlay,
	pm ProjectMemory,
	repoMap string,
) ([]llm.SystemSection, []llm.ToolSpec, int) {
	return c.resolveWithExtension(s, mode, autoVerify, webEnabled, supportsTools, overlay, pm, repoMap, "")
}

func (c *promptPrefixCache) resolveWithExtension(
	s *Session,
	mode string,
	autoVerify string,
	webEnabled bool,
	supportsTools bool,
	overlay RunOverlay,
	pm ProjectMemory,
	repoMap string,
	staticExt string,
) ([]llm.SystemSection, []llm.ToolSpec, int) {
	var goalDir string
	if overlay.Goal != nil && overlay.Goal.Status == GoalRunning {
		goalDir = formatActiveGoalDirective(overlay.Goal)
	}
	var loopDir string
	if overlay.Loop != nil && overlay.Loop.Status == LoopRunning {
		loopDir = formatActiveLoopDirective(overlay.Loop)
	}
	var regVer uint64
	if supportsTools && s.registry != nil {
		regVer = s.registry.Version()
	}
	trimmedExt := strings.TrimSpace(staticExt)
	key := promptPrefixKey{
		mode:          mode,
		autoVerify:    autoVerify,
		webEnabled:    webEnabled,
		supportsTools: supportsTools,
		registryVer:   regVer,
		pmInstr:       pm.Instructions,
		pmSkills:      pm.SkillStubs,
		repoMap:       repoMap,
		staticExt:     trimmedExt,
		goalDirective: goalDir,
		loopDirective: loopDir,
	}
	if c.valid && c.key == key {
		return c.sysSections, c.toolSpecs, c.prefixTokens
	}

	sysSections, toolSpecs, prefixTokens := buildPromptPrefix(s, mode, autoVerify, webEnabled, supportsTools, overlay, pm, repoMap, trimmedExt)

	c.valid = true
	c.key = key
	c.sysSections = sysSections
	c.toolSpecs = toolSpecs
	c.prefixTokens = prefixTokens
	return sysSections, toolSpecs, prefixTokens
}

func buildPromptPrefix(
	s *Session,
	mode string,
	autoVerify string,
	webEnabled bool,
	supportsTools bool,
	overlay RunOverlay,
	pm ProjectMemory,
	repoMap string,
	staticExt string,
) ([]llm.SystemSection, []llm.ToolSpec, int) {
	sysSections := BuildSystemSectionsWithExtension(mode, autoVerify, overlay, s.host, pm, repoMap, staticExt)
	var toolSpecs []llm.ToolSpec
	if supportsTools {
		var rawSpecs []llm.ToolSpec
		if s.registry != nil {
			rawSpecs = s.registry.StableSpecsShared(true)
		}
		sysSections, toolSpecs = applyWebPolicyImmutable(sysSections, rawSpecs, webEnabled)
	}
	if len(sysSections) > 0 {
		sysSections = sysSections[:len(sysSections):len(sysSections)]
	}
	if len(toolSpecs) > 0 {
		toolSpecs = toolSpecs[:len(toolSpecs):len(toolSpecs)]
	}
	prefixTokens := llm.EstimatePrefixTokens(sysSections, toolSpecs)
	return sysSections, toolSpecs, prefixTokens
}

const runtimeStateUpdateOpen = "<runtime_state_update>\n"
const runtimeStateUpdateClose = "\n</runtime_state_update>"

func isRuntimeStateUpdateText(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "<runtime_state_update>") && strings.HasSuffix(t, "</runtime_state_update>")
}

func runtimeStateHash(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func encodeRuntimeSig(mode, verify, goalHash, loopHash string) string {
	return mode + "\x00" + verify + "\x00" + goalHash + "\x00" + loopHash
}

func decodeRuntimeSig(sig, pinnedMode, pinnedVerify string) (mode, verify, goalHash, loopHash string) {
	if sig == "" {
		return normalizeModeOrDefault(pinnedMode), normalizeAutoVerifyOrDefault(pinnedVerify), "", ""
	}
	parts := strings.Split(sig, "\x00")
	if len(parts) != 4 {
		return normalizeModeOrDefault(pinnedMode), normalizeAutoVerifyOrDefault(pinnedVerify), "", ""
	}
	return parts[0], parts[1], parts[2], parts[3]
}

// runtimeStateUpdateText compares the current effective mode, autoVerify, Goal,
// and Loop state against the previously emitted runtime state (defaulting to the
// pinned Turn-1 system prefix baseline when prevSig is empty). It returns the
// wrapped <runtime_state_update> text (or "" if nothing changed) and the next sig.
func runtimeStateUpdateText(mode, autoVerify, pinnedMode, pinnedVerify, prevSig string, overlay RunOverlay) (string, string) {
	curMode := normalizeModeOrDefault(mode)
	curVerify := normalizeAutoVerifyOrDefault(autoVerify)
	var curGoalDir string
	if overlay.Goal != nil && overlay.Goal.Status == GoalRunning {
		curGoalDir = formatActiveGoalDirective(overlay.Goal)
	}
	var curLoopDir string
	if overlay.Loop != nil && overlay.Loop.Status == LoopRunning {
		curLoopDir = formatActiveLoopDirective(overlay.Loop)
	}
	curGoalHash := runtimeStateHash(curGoalDir)
	curLoopHash := runtimeStateHash(curLoopDir)
	nextSig := encodeRuntimeSig(curMode, curVerify, curGoalHash, curLoopHash)

	prevMode, prevVerify, prevGoalHash, prevLoopHash := decodeRuntimeSig(prevSig, pinnedMode, pinnedVerify)
	if curMode == prevMode && curVerify == prevVerify && curGoalHash == prevGoalHash && curLoopHash == prevLoopHash {
		return "", prevSig
	}

	var blocks []string
	if curMode != prevMode {
		blocks = append(blocks, formatModeDirective(curMode, curVerify))
	} else if curVerify != prevVerify {
		blocks = append(blocks, fmt.Sprintf("Post-edit verification policy updated to %s: %s", curVerify, formatVerifyClause(curVerify)))
	}
	if curGoalHash != prevGoalHash {
		if curGoalDir != "" {
			blocks = append(blocks, curGoalDir)
		} else if prevGoalHash != "" {
			if overlay.Goal != nil && overlay.Goal.Status != "" {
				blocks = append(blocks, fmt.Sprintf("Active goal status: %s (inactive).", overlay.Goal.Status))
			} else {
				blocks = append(blocks, "Active goal ended.")
			}
		}
	}
	if curLoopHash != prevLoopHash {
		if curLoopDir != "" {
			blocks = append(blocks, curLoopDir)
		} else if prevLoopHash != "" {
			if overlay.Loop != nil && overlay.Loop.Status != "" {
				blocks = append(blocks, fmt.Sprintf("Active loop status: %s (inactive).", overlay.Loop.Status))
			} else {
				blocks = append(blocks, "Active loop ended.")
			}
		}
	}
	if len(blocks) == 0 {
		return "", nextSig
	}
	return runtimeStateUpdateOpen + strings.Join(blocks, "\n\n") + runtimeStateUpdateClose, nextSig
}
