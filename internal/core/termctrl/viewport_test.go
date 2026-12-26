package termctrl

import "testing"

func TestNegotiateAndReleaseClientViewportPolicies(t *testing.T) {
	t.Parallel()

	tab := &Tab{ID: 1}

	// Single client always uses its own size under smallest policy.
	c, r, ok := tab.NegotiateViewportResize("client-a", 120, 40, "smallest")
	if !ok || c != 120 || r != 40 {
		t.Fatalf("first client smallest = (%d,%d,%v), want (120,40,true)", c, r, ok)
	}

	// Second smaller client shrinks negotiated PTY size to 80x24.
	c, r, ok = tab.NegotiateViewportResize("client-b", 80, 24, "smallest")
	if !ok || c != 80 || r != 24 {
		t.Fatalf("second smaller client smallest = (%d,%d,%v), want (80,24,true)", c, r, ok)
	}

	// Larger client resizing within bounds still yields 80x24.
	c, r, ok = tab.NegotiateViewportResize("client-a", 140, 45, "smallest")
	if !ok || c != 80 || r != 24 {
		t.Fatalf("larger client resize under smallest = (%d,%d,%v), want (80,24,true)", c, r, ok)
	}

	// Under latest policy, most recent client wins immediately.
	c, r, ok = tab.NegotiateViewportResize("client-a", 140, 45, "latest")
	if !ok || c != 140 || r != 45 {
		t.Fatalf("latest policy = (%d,%d,%v), want (140,45,true)", c, r, ok)
	}

	// Releasing smaller client-b lets remaining client-a keep/reclaim 140x45 under smallest.
	c, r, ok = tab.ReleaseClientViewport("client-b", "smallest")
	if !ok || c != 140 || r != 45 {
		t.Fatalf("after releasing client-b smallest = (%d,%d,%v), want (140,45,true)", c, r, ok)
	}

	// Direct CLI resize (empty clientID) clears multi-client viewport registrations.
	c, r, ok = tab.NegotiateViewportResize("", 100, 30, "smallest")
	if !ok || c != 100 || r != 30 {
		t.Fatalf("direct resize override = (%d,%d,%v), want (100,30,true)", c, r, ok)
	}
	if _, _, more := tab.ReleaseClientViewport("client-a", "smallest"); more {
		t.Fatal("expected release after direct resize override to be a no-op")
	}
}
