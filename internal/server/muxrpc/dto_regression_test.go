package muxrpc

import (
	"encoding/json"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func TestWorkspaceInfoToDTOPreservesFloatingSyncInputAndTermTabs(t *testing.T) {
	ws := WorkspaceInfo{
		ID:    1,
		Ref:   "w1",
		Title: "main",
		Floating: &appport.FloatingPaneInfo{
			PaneID:  99,
			PaneUID: "pn_float",
			Kind:    "terminal",
			Title:   "Scratch",
			Visible: true,
			Width:   80,
			Height:  24,
		},
		Tabs: []TabInfo{
			{
				ID:        1,
				Index:     1,
				Title:     "Main",
				Active:    true,
				SyncInput: true,
			},
		},
		Panes: []PaneInfo{
			{
				PaneID:        10,
				UID:           "pn_term",
				Kind:          "terminal",
				ActiveTermTab: 1,
				TermTabs: []appport.TerminalTabInfo{
					{ID: 1, Index: 0, Title: "zsh", Active: false},
					{ID: 2, Index: 1, Title: "logs", Active: true},
				},
			},
		},
	}

	dto := workspaceInfoToDTO(ws)
	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("marshal dto: %v", err)
	}
	var decoded daemon.MuxWorkspaceInfo
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal dto: %v", err)
	}
	if decoded.Floating == nil || decoded.Floating.PaneUID != "pn_float" || !decoded.Floating.Visible {
		t.Fatalf("Floating lost in wire DTO: %+v", decoded.Floating)
	}
	if len(decoded.Tabs) != 1 || !decoded.Tabs[0].SyncInput {
		t.Fatalf("SyncInput lost in wire DTO: %+v", decoded.Tabs)
	}
	if len(decoded.Panes) != 1 || decoded.Panes[0].ActiveTermTab != 1 || len(decoded.Panes[0].TermTabs) != 2 {
		t.Fatalf("ActiveTermTab/TermTabs lost in wire DTO: %+v", decoded.Panes)
	}
}
