package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
)

type streamingThinkingState struct {
	width            int
	frozenByteOffset int
	frozenPrefix     string
	frozenLines      []string
}

type cachedExplorationGroup struct {
	explores  int
	reads     int
	searches  int
	running   int
	animFrame int
	durLabel  string
	activeKey string
	expanded  bool
	width     int
	palette   Palette
	ascii     bool
	rows      []renderedLine
	plainLine []string
}

type cachedBlock struct {
	item          core.TranscriptItem
	streaming     bool
	width         int
	palette       Palette
	rows          []renderedLine
	plainLines    []string
	codeBlocks    []fencedCodeBlock
	mdState       *streamingMarkdownState
	thinkState    *streamingThinkingState
	lastAnimFrame int
	lastDur       string
}

type transcriptBlock struct {
	id         string
	itemID     string
	renderW    int
	groupChild bool
	groupLast  bool
	start      int
	rows       []renderedLine
	plainLines []string
}

func renderedLinePlainText(line renderedLine) string {
	txt := line.text
	if txt == "" && len(line.runs) > 0 {
		var sb strings.Builder
		for _, rn := range line.runs {
			sb.WriteString(rn.text)
		}
		txt = sb.String()
	}
	// Match the 1-cell left margin used by drawRenderedLine(r.X+1, ...).
	return " " + txt
}

func buildPlainLines(rows []renderedLine) []string {
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = renderedLinePlainText(row)
	}
	return out
}

func wrapThinkingIncremental(text string, bodyW int, state *streamingThinkingState) []string {
	norm := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if norm == "" {
		if state != nil {
			*state = streamingThinkingState{width: bodyW}
		}
		return nil
	}
	if state == nil {
		return wrapWordText(norm, bodyW)
	}
	if state.width != bodyW || state.frozenByteOffset > len(norm) || !strings.HasPrefix(norm, state.frozenPrefix) {
		*state = streamingThinkingState{width: bodyW}
	}
	tail := norm[state.frozenByteOffset:]
	if nl := strings.LastIndexByte(tail, '\n'); nl >= 0 {
		chunk := tail[:nl]
		state.frozenLines = append(state.frozenLines, wrapWordText(chunk, bodyW)...)
		state.frozenByteOffset += nl + 1
		state.frozenPrefix = norm[:state.frozenByteOffset]
		tail = norm[state.frozenByteOffset:]
	}
	var tailLines []string
	if tail != "" {
		tailLines = wrapWordText(tail, bodyW)
	}
	out := make([]string, len(state.frozenLines)+len(tailLines))
	copy(out, state.frozenLines)
	copy(out[len(state.frozenLines):], tailLines)
	return out
}

func (v *agentPaneView) toggle(ag AgentPanePort, id string) {
	v.toggleWithJump(ag, id, true)
}

func (v *agentPaneView) toggleWithJump(ag AgentPanePort, id string, jump bool) {
	if id == "" || strings.HasPrefix(id, "code:") {
		return
	}
	if v.blockRows != nil {
		if screenRow, visible := v.blockRows[id]; visible {
			v.anchorBlockID = id
			v.anchorScreenY = screenRow
			// Already visible on screen: toggle cleanly in place without yanking to row 1.
			jump = false
		}
	}
	if strings.HasPrefix(id, "group:") {
		if v.expanded == nil {
			v.expanded = map[string]bool{}
		}
		v.expanded[id] = !v.expanded[id]
	} else {
		ag.ToggleItem(id)
	}
	v.selected = id
	if jump {
		v.jump = true
	}
}

func (v *agentPaneView) hasBlock(id string) bool {
	for _, b := range v.blocks {
		if b == id {
			return true
		}
	}
	return false
}

func (v *agentPaneView) selectCopyTarget(key string) {
	if len(v.copyTargets) == 0 {
		return
	}
	i := -1
	for k, id := range v.copyTargets {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		i = len(v.copyTargets) - 1
	} else if key == "{" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.copyTargets)-1)
	}
	v.selected = v.copyTargets[i]
	v.jump = true
}

func (v *agentPaneView) selectBlock(key string) {
	if len(v.blocks) == 0 {
		return
	}
	i := -1
	for k, id := range v.blocks {
		if id == v.selected {
			i = k
			break
		}
	}
	if i < 0 {
		// Start from the most recent block regardless of [ or ] when nothing is selected yet.
		i = len(v.blocks) - 1
	} else if key == "[" {
		i = max(0, i-1)
	} else {
		i = min(i+1, len(v.blocks)-1)
	}
	v.selected = v.blocks[i]
	v.jump = true
}

const (
	thinkingStreamPreviewLines = 6
	toolDetailMaxPreviewLines  = 24
	toolDetailHeadLines        = 18
	toolDetailTailLines        = 4
)

func exploration(it core.TranscriptItem) bool {
	if it.Kind != core.ItemToolCall || (it.ToolStatus != "done" && it.ToolStatus != "running") {
		return false
	}
	switch it.ToolName {
	case "Read", "ReadMany", "FileInfo", "Glob", "Grep", "ListDir", "Outline", "Git", "web_search", "web_fetch":
		return true
	}
	return false
}

func isReadExplorationTool(name string) bool {
	switch name {
	case "Read", "ReadMany", "FileInfo", "Outline":
		return true
	}
	return false
}

func isSearchExplorationTool(name string) bool {
	switch name {
	case "Glob", "Grep", "ListDir", "web_search", "web_fetch":
		return true
	}
	return false
}

// explorationGroupRange computes the contiguous exploration group starting at
// items[start], bridging only over finished thinking blocks that are collapsed
// or hidden under thinkMode. Shared by both transcript rendering and copy/yank.
func explorationGroupRange(items []core.TranscriptItem, start int, thinkMode string) (end, explores, reads, searches, running int, totalMs int64, activeTitles []string) {
	if start < 0 || start >= len(items) || !exploration(items[start]) {
		return start, 0, 0, 0, 0, 0, nil
	}
	j := start
	lastExplore := start
	for j < len(items) {
		cur := items[j]
		if exploration(cur) {
			explores++
			if isReadExplorationTool(cur.ToolName) {
				reads++
			} else if isSearchExplorationTool(cur.ToolName) {
				searches++
			}
			if cur.ToolStatus == "running" {
				running++
				if !cur.CreatedAt.IsZero() {
					if ms := time.Since(cur.CreatedAt).Milliseconds(); ms > 0 {
						totalMs += ms
					}
				}
				if len(activeTitles) < 2 {
					t := cur.Title
					if t == "" {
						t = cur.ToolName
					}
					activeTitles = append(activeTitles, t)
				}
			} else {
				totalMs += cur.DurationMs
			}
			lastExplore = j
			j++
			continue
		}
		if cur.Kind == core.ItemThinking && cur.Finished && (cur.Collapsed || thinkMode == config.ThinkingDisplayHidden) {
			j++
			continue
		}
		break
	}
	return lastExplore + 1, explores, reads, searches, running, totalMs, activeTitles
}

func formatExplorationCounts(reads, searches, checks int) string {
	var parts []string
	if reads > 0 {
		if reads == 1 {
			parts = append(parts, "1 file")
		} else {
			parts = append(parts, fmt.Sprintf("%d files", reads))
		}
	}
	if searches > 0 {
		if searches == 1 {
			parts = append(parts, "1 search")
		} else {
			parts = append(parts, fmt.Sprintf("%d searches", searches))
		}
	}
	if checks > 0 {
		if checks == 1 {
			parts = append(parts, "1 check")
		} else {
			parts = append(parts, fmt.Sprintf("%d checks", checks))
		}
	}
	return strings.Join(parts, ", ")
}

type transcriptBlockKind uint8

const (
	blockNone transcriptBlockKind = iota
	blockUser
	blockAssistant
	blockAction
	blockSystem
	blockError
)

func blockKindForItem(it core.TranscriptItem) transcriptBlockKind {
	switch it.Kind {
	case core.ItemUser:
		return blockUser
	case core.ItemAssistant:
		return blockAssistant
	case core.ItemToolCall, core.ItemThinking:
		return blockAction
	case core.ItemError:
		return blockError
	default:
		return blockSystem
	}
}

func needsSpacerBetween(prevKind, nextKind transcriptBlockKind, prevMultiLine bool) bool {
	_ = prevMultiLine
	if prevKind == blockNone {
		return false
	}
	switch nextKind {
	case blockUser, blockAssistant, blockAction:
		return true
	case blockSystem, blockError:
		return prevKind != blockSystem
	default:
		return false
	}
}

const groupChildIndentW = 4

func stripLeadingTwoSpaces(runs []styledRun) []styledRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]styledRun, 0, len(runs))
	rem := 2
	for _, rn := range runs {
		if rem > 0 {
			txt := rn.text
			for rem > 0 && strings.HasPrefix(txt, " ") {
				txt = txt[1:]
				rem--
			}
			if txt == "" {
				continue
			}
			rn.text = txt
		}
		out = append(out, rn)
	}
	return out
}

func (c *agentController) indentGroupChildRows(rows []renderedLine, isLast bool) ([]renderedLine, []string) {
	a := c.a
	if len(rows) == 0 {
		return nil, nil
	}
	// Child tool/thinking rows already carry a 2-col process-channel indent.
	// Strip those 2 leading spaces and prepend a 6-col nested tree rail so the
	// net added width stays exactly groupChildIndentW (4 cols):
	//   top-level group: col 2 ("  ● Explored")
	//   nested children: col 4 ("    │ ● Read a.go", "    ╰ ● Grep foo")
	headPrefix := "    │ "
	contPrefix := "    │ "
	if isLast {
		headPrefix = "    ╰ "
		contPrefix = "      "
	}
	if a.ascii {
		headPrefix = "    | "
		contPrefix = "    | "
		if isLast {
			headPrefix = "    `-"
			contPrefix = "      "
		}
	}
	out := make([]renderedLine, len(rows))
	plain := make([]string, len(rows))
	for i, row := range rows {
		pfx := contPrefix
		if i == 0 {
			pfx = headPrefix
		}
		var runs []styledRun
		runs = append(runs, styledRun{text: pfx, style: a.styles.Border.Dim(true)})
		if len(row.runs) > 0 {
			runs = append(runs, stripLeadingTwoSpaces(row.runs)...)
		} else if row.text != "" {
			txt := row.text
			for k := 0; k < 2 && strings.HasPrefix(txt, " "); k++ {
				txt = txt[1:]
			}
			runs = append(runs, styledRun{text: txt, style: row.style})
		}
		indented := newRunsLine(row.style, row.fill, runs...)
		indented.codeBlockNum = row.codeBlockNum
		out[i] = indented
		plain[i] = renderedLinePlainText(indented)
	}
	return out, plain
}

func (c *agentController) effectiveThinkingDisplay(snap core.AgentSnapshot) string {
	a := c.a
	if snap.ThinkingDisplay != "" {
		return snap.ThinkingDisplay
	}
	return a.cfg.NativeAgent.UI.EffectiveThinkingDisplay()
}

func thinkingSummary(text string) string {
	for _, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		s := strings.TrimSpace(raw)
		s = strings.TrimLeft(s, "#>-*• ")
		s = strings.TrimSpace(s)
		if s != "" {
			return s
		}
	}
	return ""
}
