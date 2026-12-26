package termctrl

import (
	"strings"
	"time"
)

type clientViewport struct {
	cols      int
	rows      int
	updatedAt time.Time
	order     uint64
}

// NegotiateViewportResize updates clientID's viewport size on t and computes
// the negotiated target PTY dimensions under policy ("smallest" | "latest").
// When clientID is empty (e.g. explicit CLI resize), multi-client negotiation
// state is cleared and the requested cols x rows are returned directly.
// The caller MUST hold t.VTMu.
func (t *Tab) NegotiateViewportResize(clientID string, cols, rows int, policy string) (outCols, outRows int, shouldResize bool) {
	if t == nil || cols <= 0 || rows <= 0 {
		return 0, 0, false
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		t.clientViewports = nil
		if t.Session != nil && t.Session.Width == cols && t.Session.Height == rows {
			return cols, rows, false
		}
		return cols, rows, true
	}

	if t.clientViewports == nil {
		t.clientViewports = make(map[string]clientViewport)
	}
	t.viewportOrder++
	t.clientViewports[clientID] = clientViewport{
		cols:      cols,
		rows:      rows,
		updatedAt: time.Now(),
		order:     t.viewportOrder,
	}

	outCols, outRows = computeNegotiatedSize(t.clientViewports, policy)
	if outCols <= 0 || outRows <= 0 {
		return 0, 0, false
	}
	if t.Session != nil && t.Session.Width == outCols && t.Session.Height == outRows {
		return outCols, outRows, false
	}
	return outCols, outRows, true
}

// ReleaseClientViewport removes clientID's viewport registration on t and
// returns recalculated PTY dimensions when remaining viewers require a resize.
// The caller MUST hold t.VTMu.
func (t *Tab) ReleaseClientViewport(clientID, policy string) (outCols, outRows int, shouldResize bool) {
	if t == nil || len(t.clientViewports) == 0 {
		return 0, 0, false
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return 0, 0, false
	}
	if _, ok := t.clientViewports[clientID]; !ok {
		return 0, 0, false
	}
	delete(t.clientViewports, clientID)
	if len(t.clientViewports) == 0 {
		return 0, 0, false
	}
	outCols, outRows = computeNegotiatedSize(t.clientViewports, policy)
	if outCols <= 0 || outRows <= 0 {
		return 0, 0, false
	}
	if t.Session != nil && t.Session.Width == outCols && t.Session.Height == outRows {
		return outCols, outRows, false
	}
	return outCols, outRows, true
}

func computeNegotiatedSize(viewports map[string]clientViewport, policy string) (int, int) {
	if len(viewports) == 0 {
		return 0, 0
	}
	if strings.EqualFold(strings.TrimSpace(policy), "latest") {
		var best clientViewport
		for _, vp := range viewports {
			if vp.order >= best.order {
				best = vp
			}
		}
		return best.cols, best.rows
	}
	minCols, minRows := 0, 0
	for _, vp := range viewports {
		if minCols == 0 || vp.cols < minCols {
			minCols = vp.cols
		}
		if minRows == 0 || vp.rows < minRows {
			minRows = vp.rows
		}
	}
	return minCols, minRows
}
