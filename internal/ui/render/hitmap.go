package render

import "dodo/internal/core/layout"

// HitKind categorizes interactive screen regions recorded during View().
type HitKind uint8

const (
	HitNone HitKind = iota
	HitPane
	HitDivider
	HitSidebarEdge
	HitSidebarItem
	HitTab
	HitTermTab
	HitButton
	HitScrollTrack
	HitModal
	HitBackdrop
	HitStatusPill
)

// String returns a human-readable name for debugging and test diagnostics.
func (k HitKind) String() string {
	switch k {
	case HitPane:
		return "pane"
	case HitDivider:
		return "divider"
	case HitSidebarEdge:
		return "sidebar-edge"
	case HitSidebarItem:
		return "sidebar-item"
	case HitTab:
		return "tab"
	case HitTermTab:
		return "term-tab"
	case HitButton:
		return "button"
	case HitScrollTrack:
		return "scroll-track"
	case HitModal:
		return "modal"
	case HitBackdrop:
		return "backdrop"
	case HitStatusPill:
		return "status-pill"
	default:
		return "none"
	}
}

// HitTarget declares an interactive hit-testable rectangle with Z-order priority.
type HitTarget struct {
	Rect   layout.Rect
	Kind   HitKind
	ID     string
	Index  int
	Data   any
	ZIndex int
}

// HitMap stores declarative mouse hit targets populated during each render pass.
type HitMap struct {
	targets []HitTarget
}

// NewHitMap creates an empty HitMap.
func NewHitMap() *HitMap {
	return &HitMap{}
}

// Add registers target if its Rect has positive width and height.
func (m *HitMap) Add(target HitTarget) {
	if m == nil || target.Rect.W <= 0 || target.Rect.H <= 0 {
		return
	}
	m.targets = append(m.targets, target)
}

// Hit finds the topmost HitTarget containing (x, y).
// Targets with higher ZIndex win; ties are broken by last-added order.
func (m *HitMap) Hit(x, y int) (HitTarget, bool) {
	if m == nil || len(m.targets) == 0 {
		return HitTarget{}, false
	}
	var best HitTarget
	found := false
	for _, t := range m.targets {
		if !t.Rect.Contains(x, y) {
			continue
		}
		if !found || t.ZIndex >= best.ZIndex {
			best = t
			found = true
		}
	}
	return best, found
}

// Clear resets the HitMap while retaining allocated slice capacity for reuse.
func (m *HitMap) Clear() {
	if m == nil {
		return
	}
	clear(m.targets)
	m.targets = m.targets[:0]
}

// Len returns the number of registered hit targets.
func (m *HitMap) Len() int {
	if m == nil {
		return 0
	}
	return len(m.targets)
}

// Targets returns a copy of all currently registered hit targets.
func (m *HitMap) Targets() []HitTarget {
	if m == nil || len(m.targets) == 0 {
		return nil
	}
	out := make([]HitTarget, len(m.targets))
	copy(out, m.targets)
	return out
}
