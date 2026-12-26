package fuzzy

import (
	"slices"
	"testing"
)

func TestFuzzyMatchAndRanking(t *testing.T) {
	if r := Score("", "internal/tui/app.go", true); !r.Matched || r.Score != 0 {
		t.Fatalf("empty query should match with 0 score, got %+v", r)
	}
	if r := Score("xyz", "internal/tui/app.go", true); r.Matched {
		t.Fatalf("expected non-match, got %+v", r)
	}

	q := Prepare("tui app")
	if !q.Possible("internal/tui/app.go") {
		t.Fatal("Possible rejected matching candidate")
	}
	if q.Possible("internal/core/workspace.go") {
		t.Fatal("Possible accepted non-matching candidate")
	}
	multi := q.Score("internal/tui/app.go", true)
	if !multi.Matched || len(multi.Indices) != 6 || !slices.IsSorted(multi.Indices) {
		t.Fatalf("unexpected multi-token result: %+v", multi)
	}

	baseHit := Score("foo", "a/b/fooBar.go", true)
	dirHit := Score("foo", "foo/bar/bazQuux.go", true)
	if !baseHit.Matched || !dirHit.Matched || baseHit.Score <= dirHit.Score {
		t.Fatalf("expected basename match (%d) to outrank directory match (%d)", baseHit.Score, dirHit.Score)
	}

	camel := Score("fb", "fooBar", false)
	mid := Score("fb", "axfxby", false)
	if !camel.Matched || !mid.Matched || camel.Score <= mid.Score {
		t.Fatalf("expected boundary match (%d) > mid-word match (%d)", camel.Score, mid.Score)
	}
}
