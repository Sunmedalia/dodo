package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStripJSONCCommentsTrailingCommasAndBOM(t *testing.T) {
	input := "\xEF\xBB\xBF{\n" +
		"  // line comment with \"quotes\" and // nested\n" +
		"  \"url\": \"https://example.com/*keep*/\",\n" +
		"  /* block\n" +
		"     comment */\n" +
		"  \"items\": [\n" +
		"    1,\n" +
		"    2,\n" +
		"  ],\n" +
		"}\n"
	stripped := StripJSONC([]byte(input))
	if !json.Valid(stripped) {
		t.Fatalf("StripJSONC produced invalid JSON:\n%s", string(stripped))
	}
	var got struct {
		URL   string `json:"url"`
		Items []int  `json:"items"`
	}
	if err := UnmarshalJSONC("config.jsonc", []byte(input), &got); err != nil {
		t.Fatalf("UnmarshalJSONC failed: %v", err)
	}
	if got.URL != "https://example.com/*keep*/" || len(got.Items) != 2 {
		t.Fatalf("unexpected decoded payload: %+v", got)
	}
	if !HasJSONCFeatures([]byte(input)) {
		t.Fatal("expected HasJSONCFeatures=true")
	}
	if HasJSONCFeatures([]byte(`{"url": "https://example.com/*ok*/"}`)) {
		t.Fatal("expected HasJSONCFeatures=false for plain JSON with // inside string")
	}
}

func TestFormatJSONErrorPreservesLineAndCol(t *testing.T) {
	input := "{\n  // comment line 2\n  \"a\": 1,\n  \"b\": nope\n}\n"
	var out map[string]any
	err := UnmarshalJSONC("/tmp/my/config.jsonc", []byte(input), &out)
	if err == nil {
		t.Fatal("expected syntax error")
	}
	if !strings.Contains(err.Error(), "config.jsonc:4:") {
		t.Fatalf("expected line 4 in error, got: %v", err)
	}
}

func TestPatchJSONCPreservesCommentsAcrossReplaceInsertDelete(t *testing.T) {
	orig := `{
  // Top comment
  "theme": {
    "name": "dodo", // inline theme note
    "background": "#000000", /* dark bg override */
    "customMeta": true
  },
  /* multi-line
     shell comment */
  "shell": "/bin/zsh" // preferred shell
}
`
	patched, err := PatchJSONC([]byte(orig), []JSONCPatch{
		{Path: []string{"theme", "name"}, Value: "github-light"},
		{Path: []string{"theme", "background"}, Delete: true},
		{Path: []string{"terminalScrollback"}, Value: 25000},
	})
	if err != nil {
		t.Fatalf("PatchJSONC failed: %v", err)
	}
	text := string(patched)
	for _, want := range []string{
		"// Top comment",
		"// inline theme note",
		"/* multi-line",
		"// preferred shell",
		`"name": "github-light"`,
		`"customMeta": true`,
		`"terminalScrollback": 25000`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q preserved in patched output:\n%s", want, text)
		}
	}
	if strings.Contains(text, `"background"`) {
		t.Fatalf("expected background deleted:\n%s", text)
	}
	var parsed map[string]any
	if err := UnmarshalJSONC("config.jsonc", patched, &parsed); err != nil {
		t.Fatalf("patched JSONC failed parse: %v\n%s", err, text)
	}
}

func TestPatchJSONCDeleteLastMemberRemovesLeadingComma(t *testing.T) {
	orig := "{\n  \"a\": 1,\n  \"b\": 2\n}\n"
	patched, err := PatchJSONC([]byte(orig), []JSONCPatch{
		{Path: []string{"b"}, Delete: true},
	})
	if err != nil {
		t.Fatalf("PatchJSONC delete failed: %v", err)
	}
	if !json.Valid(patched) {
		t.Fatalf("expected strict valid JSON after deleting last member, got:\n%s", string(patched))
	}
	if strings.Contains(string(patched), `"b"`) {
		t.Fatalf("b was not deleted: %s", string(patched))
	}
}

func TestPatchJSONCHandlesEmptyAndNestedCreation(t *testing.T) {
	patched, err := PatchJSONC([]byte(""), []JSONCPatch{
		{Path: []string{"nativeAgent", "maxStepsPerTurn"}, Value: 40},
	})
	if err != nil {
		t.Fatalf("PatchJSONC on empty failed: %v", err)
	}
	var got struct {
		NativeAgent struct {
			MaxStepsPerTurn int `json:"maxStepsPerTurn"`
		} `json:"nativeAgent"`
	}
	if err := UnmarshalJSONC("config.jsonc", patched, &got); err != nil {
		t.Fatal(err)
	}
	if got.NativeAgent.MaxStepsPerTurn != 40 {
		t.Fatalf("maxStepsPerTurn = %d, want 40", got.NativeAgent.MaxStepsPerTurn)
	}
}
