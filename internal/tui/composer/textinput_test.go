package composer

import "testing"

func TestSanitizeSingleLine(t *testing.T) {
	if got := SanitizeSingleLine("a\r\nb\rc\td\x00e"); got != "a b c de" {
		t.Fatalf("SanitizeSingleLine = %q, want %q", got, "a b c de")
	}
}

func TestTextInputGraphemeAndWordEditing(t *testing.T) {
	var ti TextInput
	ti.SetValue("a中e\u0301b")
	if !ti.MoveLeft() || ti.Cursor() != len([]rune("a中e\u0301")) {
		t.Fatalf("MoveLeft from end = %d", ti.Cursor())
	}
	if !ti.Backspace() || ti.Value() != "a中b" {
		t.Fatalf("Backspace combining grapheme = %q, want %q", ti.Value(), "a中b")
	}
	if !ti.MoveLeft() || !ti.Delete() || ti.Value() != "ab" {
		t.Fatalf("Delete wide char = %q, want %q", ti.Value(), "ab")
	}

	ti.SetValue("hello world_2!")
	ti.MoveWordLeft()
	ti.MoveWordLeft()
	if got := ti.Cursor(); got != 6 {
		t.Fatalf("MoveWordLeft cursor = %d, want 6", got)
	}
	ti.SetValueSelected("old")
	if !ti.Insert("new") || ti.Value() != "new" {
		t.Fatalf("Insert over selectedAll = %q, want %q", ti.Value(), "new")
	}
	ti.SetValueSelected("keep")
	ti.MoveLeft()
	ti.Insert("X")
	if ti.Value() != "keeXp" {
		t.Fatalf("navigation should deselect before insert, got %q", ti.Value())
	}
}
