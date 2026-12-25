package core

import (
	"fmt"
	"strings"

	"dodo/internal/review"
	"dodo/internal/terminal"
)

// KernelAgentBadge describes a detected foreground CLI agent inside a terminal pane.
type KernelAgentBadge struct {
	ID        string
	Name      string
	Running   bool
	Completed bool
}

// KernelCapturedPane is a complete post-inspection pane capture ready for both
// internal/core orchestration consumers (grouporch) and internal/server RPCs.
type KernelCapturedPane struct {
	DaemonID       string
	Info           KernelPaneInfo
	Foreground     string
	DetectedAgent  *KernelAgentBadge
	Cursor         *KernelCursorInfo
	ScrollbackLen  int
	AltScreen      bool
	BracketedPaste bool
	FeedSeq        uint64
	CmdSeq         uint64
	ShellState     string
	LastExitCode   *int
	AgentSnapshot  *AgentSnapshot
	Hash           string
	Changed        bool
	Text           string
	Lines          []string
}

// KernelDetectedAgentBadge constructs a KernelAgentBadge combining live OS
// inspection metadata with cached DetectedTerminalAgent running/completed flags.
func KernelDetectedAgentBadge(id, name string, det *DetectedTerminalAgent) *KernelAgentBadge {
	if id == "" {
		return nil
	}
	badge := &KernelAgentBadge{ID: id, Name: name}
	if det != nil && det.Agent == id {
		badge.Running = det.Running
		badge.Completed = det.CodexDone()
	}
	return badge
}

// ApplyKernelExternalAgentStaleness marks cached hook telemetry stale when
// contradicted by live terminal state and clears hook-sourced blocks so unified
// state never stays stuck in "blocked".
func ApplyKernelExternalAgentStaleness(info *KernelPaneInfo, shellIdle bool, insp terminal.Inspection, det *DetectedTerminalAgent) {
	if info == nil || info.ExternalAgent == "" {
		return
	}
	if !shellIdle && !kernelExternalAgentStaleFromInspection(info.ExternalAgent, insp, det) {
		return
	}
	info.ExternalAgentStale = true
	if info.BlockSource == "hook" {
		info.Blocked = false
		info.BlockSource = ""
		info.BlockKind = ""
		info.BlockSummary = ""
		info.PendingPermissions = 0
	}
	if (info.ExternalAgentState == "running" || info.ExternalAgentState == "permission") && !info.Blocked {
		idle := !info.Exited && shellIdle
		info.Idle = &idle
	}
}

// KernelComputeUnifiedPaneState computes the normalized pane state string using
// enriched live inspection metadata.
func KernelComputeUnifiedPaneState(info KernelPaneInfo, badge *KernelAgentBadge) string {
	switch info.Kind {
	case PaneTerminal:
		if info.Exited {
			return "exited"
		}
		if info.Blocked || (info.ExternalAgentState == "permission" && !info.ExternalAgentStale) {
			return "blocked"
		}
		if info.ExternalAgent != "" && info.ExternalAgentState != "" && !info.ExternalAgentStale {
			return info.ExternalAgentState
		}
		if badge != nil && badge.ID != "" {
			if badge.Completed {
				return "completed"
			}
			if badge.Running {
				return "running"
			}
			return "idle"
		}
		if info.Idle != nil && *info.Idle {
			return "idle"
		}
		return "busy"
	case PaneAgent:
		if info.AgentTurnActive {
			return "running"
		}
		if info.Blocked || info.PendingPermissions > 0 {
			return "blocked"
		}
		if info.AgentState != "" {
			return info.AgentState
		}
		return "idle"
	default:
		return ""
	}
}

// RenderDiffCapture formats review files as a compact summary or unified diff text.
func RenderDiffCapture(files []*review.File, full bool) string {
	var b strings.Builder
	for _, f := range files {
		if !full {
			fmt.Fprintf(&b, "%s (+%d -%d)\n", f.RelPath, f.Added, f.Removed)
			continue
		}
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", f.RelPath, f.RelPath)
		for _, h := range f.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.DisplayOldLo+1, max(0, h.DisplayOldHi-h.DisplayOldLo), h.DisplayNewLo+1, max(0, h.DisplayNewHi-h.DisplayNewLo))
			for _, row := range h.Rows {
				switch {
				case row.Removed && row.Added:
					fmt.Fprintf(&b, "-%s\n+%s\n", row.OldLine, row.NewLine)
				case row.Removed:
					fmt.Fprintf(&b, "-%s\n", row.OldLine)
				case row.Added:
					fmt.Fprintf(&b, "+%s\n", row.NewLine)
				default:
					fmt.Fprintf(&b, " %s\n", row.NewLine)
				}
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// CapturePaneEnriched captures a pane via Kernel.CapturePane and completes
// post-lock rendering, OS process inspection, staleness detection, line slicing,
// and content hashing.
func (k *Kernel) CapturePaneEnriched(req KernelCaptureRequest, lastLines int, sinceHash string) (KernelCapturedPane, error) {
	cap, err := k.CapturePane(req)
	if err != nil {
		return KernelCapturedPane{}, err
	}
	info := cap.Info
	if cap.UnchangedBySeq {
		return KernelCapturedPane{
			DaemonID:     cap.DaemonID,
			Info:         info,
			AltScreen:    cap.AltScreen,
			FeedSeq:      cap.FeedSeq,
			ShellState:   cap.ShellState,
			LastExitCode: cap.LastExitCode,
			Changed:      false,
		}, nil
	}

	text := cap.Text
	if info.Kind == PaneDiff {
		text = RenderDiffCapture(cap.DiffFiles, req.FullDiff)
	}
	if cap.CaptureInbox {
		text = k.RenderInboxCapture()
	}
	if cap.CaptureGroup {
		text = k.RenderGroupCapture(cap.CaptureGroupID)
	}

	var fg string
	var detBadge *KernelAgentBadge
	inspectedLive := false
	detStatus := info.DetectedAgent
	if info.MetaSnapshot != nil {
		insp := terminal.InspectSnapshot(*info.MetaSnapshot)
		ApplyKernelExternalAgentStaleness(&info, info.ShellIdle, insp, detStatus)
		fg = insp.Foreground
		if insp.ShellPID > 0 || insp.ForegroundPGID > 0 || insp.Agent != "" {
			inspectedLive = true
		}
		if insp.Agent != "" {
			detBadge = KernelDetectedAgentBadge(insp.Agent, insp.AgentName, detStatus)
		}
	}
	if !inspectedLive && detBadge == nil && detStatus != nil && detStatus.Agent != "" {
		detBadge = KernelDetectedAgentBadge(detStatus.Agent, detStatus.AgentName, detStatus)
		if fg == "" {
			fg = detStatus.Foreground
		}
	}
	if inspectedLive || detBadge != nil || info.ExternalAgentStale {
		info.Foreground = fg
		info.State = KernelComputeUnifiedPaneState(info, detBadge)
	}

	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	} else {
		lines = []string{}
	}
	if lastLines > 0 && len(lines) > lastLines {
		lines = lines[len(lines)-lastLines:]
		text = strings.Join(lines, "\n")
	}
	hash := terminal.HashScreenText(text)
	changed := sinceHash == "" || sinceHash != hash
	if !changed {
		text = ""
		lines = nil
	}
	return KernelCapturedPane{
		DaemonID:       cap.DaemonID,
		Info:           info,
		Foreground:     fg,
		DetectedAgent:  detBadge,
		Cursor:         cap.Cursor,
		ScrollbackLen:  cap.ScrollbackLen,
		AltScreen:      cap.AltScreen,
		BracketedPaste: cap.BracketedPaste,
		FeedSeq:        cap.FeedSeq,
		CmdSeq:         cap.CmdSeq,
		ShellState:     cap.ShellState,
		LastExitCode:   cap.LastExitCode,
		AgentSnapshot:  cap.AgentSnapshot,
		Hash:           hash,
		Changed:        changed,
		Text:           text,
		Lines:          lines,
	}, nil
}
