package cli

import (
	"bytes"
	"strings"
	"testing"

	group "dodo/internal/group/proto"
)

func TestBindRoundPolicyReportBackFlags(t *testing.T) {
	fs, _ := newGroupFlagSet("policy", muxGlobalOpts{})
	patch := &group.PolicyPatch{}
	bindRoundPolicy(fs, patch)
	if err := fs.Parse([]string{"--report-back", "off", "--max-report-back-waves", "5"}); err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if patch.ReportBackOnHandoff == nil || *patch.ReportBackOnHandoff {
		t.Fatalf("expected ReportBackOnHandoff=false, got %v", patch.ReportBackOnHandoff)
	}
	if patch.MaxReportBackWaves == nil || *patch.MaxReportBackWaves != 5 {
		t.Fatalf("expected MaxReportBackWaves=5, got %v", patch.MaxReportBackWaves)
	}

	fs2, _ := newGroupFlagSet("policy", muxGlobalOpts{})
	patch2 := &group.PolicyPatch{}
	bindRoundPolicy(fs2, patch2)
	if err := fs2.Parse([]string{"--max-report-back-waves", "25"}); err == nil {
		t.Fatal("expected error for --max-report-back-waves 25")
	}

	var buf bytes.Buffer
	pol := group.DefaultPolicy()
	pol.ReportBackOnHandoff = false
	pol.MaxReportBackWaves = 7
	printRoundPolicy(&buf, pol)
	if !strings.Contains(buf.String(), "reportBack=false maxReportBackWaves=7") {
		t.Fatalf("unexpected printRoundPolicy output: %s", buf.String())
	}
}

func TestGroupCmdGoalValidation(t *testing.T) {
	var out, errBuf bytes.Buffer
	env := muxCLIEnv{Stdout: &out, Stderr: &errBuf, Stdin: strings.NewReader("")}

	cases := [][]string{
		{},
		{"dev"},
		{"dev", "@lead"},
		{"dev", "@lead", "--max-waves", "0", "ship it"},
		{"dev", "@lead", "--max-waves", "21", "ship it"},
		{"dev", "@lead", "--timeout", "0s", "ship it"},
	}
	for _, args := range cases {
		code, err := groupCmdGoal(muxGlobalOpts{}, args, env)
		if code == 0 || err == nil {
			t.Fatalf("expected validation error for args %v, got code=%d err=%v", args, code, err)
		}
	}
}

func TestGroupCmdNoReportBackFlagParses(t *testing.T) {
	fs, _ := newGroupFlagSet("send", muxGlobalOpts{})
	noRB := fs.Bool("no-report-back", false, "")
	if _, err := parseInterspersedFlags(fs, []string{"dev", "--no-report-back", "@alice hi"}); err != nil {
		t.Fatalf("expected --no-report-back to parse cleanly: %v", err)
	}
	if !*noRB {
		t.Fatal("expected --no-report-back to be true")
	}
}
