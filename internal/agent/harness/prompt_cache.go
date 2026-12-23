package harness

import "dodo/internal/agent/llm"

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
	key := promptPrefixKey{
		mode:          mode,
		autoVerify:    autoVerify,
		webEnabled:    webEnabled,
		supportsTools: supportsTools,
		registryVer:   regVer,
		pmInstr:       pm.Instructions,
		pmSkills:      pm.SkillStubs,
		repoMap:       repoMap,
		goalDirective: goalDir,
		loopDirective: loopDir,
	}
	if c.valid && c.key == key {
		return c.sysSections, c.toolSpecs, c.prefixTokens
	}

	sysSections := BuildSystemSectionsWithOverlay(mode, autoVerify, overlay, s.host, pm, repoMap)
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

	c.valid = true
	c.key = key
	c.sysSections = sysSections
	c.toolSpecs = toolSpecs
	c.prefixTokens = prefixTokens
	return sysSections, toolSpecs, prefixTokens
}
