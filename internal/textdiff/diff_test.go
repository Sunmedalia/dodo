package textdiff

import "testing"

func TestCountChanges(t *testing.T) {
	if a, r := CountChanges("a\nb\n", "a\nb\n"); a != 0 || r != 0 {
		t.Fatalf("equal texts: got (%d,%d)", a, r)
	}
	if a, r := CountChanges("", "a\nb\n"); a != 2 || r != 0 {
		t.Fatalf("create: got (%d,%d)", a, r)
	}
	if a, r := CountChanges("a\nb\nc\n", "a\nx\ny\nc\n"); a != 2 || r != 1 {
		t.Fatalf("replace middle: got (%d,%d)", a, r)
	}
}

func TestComputeLineHunks(t *testing.T) {
	hunks, tooLarge := ComputeLineHunks("one\ntwo\nthree\nfour\n", "one\nTWO\nthree\nfour\nfive\n")
	if tooLarge {
		t.Fatal("unexpected tooLarge")
	}
	if len(hunks) != 2 {
		t.Fatalf("expected 2 hunks, got %+v", hunks)
	}
	if hunks[0] != (LineHunk{BaseStartLine: 1, BaseLineCount: 1, CurrStartLine: 1, CurrLineCount: 1}) {
		t.Fatalf("hunk[0] mismatch: %+v", hunks[0])
	}
	if hunks[1] != (LineHunk{BaseStartLine: 4, BaseLineCount: 0, CurrStartLine: 4, CurrLineCount: 1}) {
		t.Fatalf("hunk[1] mismatch: %+v", hunks[1])
	}
}
