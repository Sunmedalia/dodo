package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"dodo/internal/appport"
)

func muxCmdReview(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	if len(args) == 0 {
		return muxCmdReviewList(g, nil, env)
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if sub == "-h" || sub == "--help" || sub == "help" {
		fmt.Fprintln(env.Stdout, "Usage: dodo mux review [list|hunks|expand|accept|reject|undo] [flags] [file]")
		return 0, nil
	}
	if strings.HasPrefix(sub, "-") {
		return muxCmdReviewList(g, args, env)
	}
	rest := args[1:]
	switch sub {
	case "list", "ls":
		return muxCmdReviewList(g, rest, env)
	case "hunks", "show":
		return muxCmdReviewHunks(g, rest, env)
	case "expand":
		return muxCmdReviewExpand(g, rest, env)
	case "accept", "reject", "undo":
		return muxCmdReviewDecide(g, sub, rest, env)
	default:
		return 1, fmt.Errorf("unknown review subcommand %q (use list|hunks|expand|accept|reject|undo)", sub)
	}
}

func muxCmdReviewList(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux review list", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var wsID int
	fs.IntVar(&wsID, "w", 0, "workspace ID (defaults to active workspace)")
	fs.IntVar(&wsID, "workspace", 0, "workspace ID (defaults to active workspace)")
	if _, err := parseInterspersedFlags(fs, args); err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, err := env.appClient(rd.SocketPath).Review.ListReviewFiles(ctx, wsID)
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, snap)
	}
	if len(snap.Files) == 0 {
		fmt.Fprintln(env.Stdout, "No pending review files.")
		return 0, nil
	}
	tw := tabwriter.NewWriter(env.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "FILE\tSTATUS\tHUNKS\tCHANGES\tREV")
	for _, f := range snap.Files {
		fmt.Fprintf(tw, "%s\t%s\t%d\t+%d/-%d\t%d\n", f.RelPath, f.Status, len(f.Hunks), f.Added, f.Removed, f.Revision)
	}
	return 0, tw.Flush()
}

func muxCmdReviewHunks(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux review hunks", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var wsID int
	fs.IntVar(&wsID, "w", 0, "workspace ID")
	fs.IntVar(&wsID, "workspace", 0, "workspace ID")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("mux review hunks requires <file>")
	}
	targetPath := posArgs[0]
	normTarget := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(targetPath), `\`, `/`))), "./")
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, err := env.appClient(rd.SocketPath).Review.ListReviewFiles(ctx, wsID)
	if err != nil {
		return 1, err
	}
	for _, f := range snap.Files {
		normRel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(strings.ReplaceAll(strings.TrimSpace(f.RelPath), `\`, `/`))), "./")
		if f.Path == targetPath || filepath.Clean(f.Path) == filepath.Clean(targetPath) || f.RelPath == targetPath || normRel == normTarget {
			if g.JSON {
				return 0, writeJSON(env.Stdout, f)
			}
			fmt.Fprintf(env.Stdout, "%s (%s rev=%d +%d/-%d)\n", f.RelPath, f.Status, f.Revision, f.Added, f.Removed)
			for _, h := range f.Hunks {
				fmt.Fprintf(env.Stdout, "  #%d %s (+%d/-%d ctx:↑%d/↓%d)\n", h.Index, h.Header, h.Added, h.Removed, h.ContextAbove, h.ContextBelow)
				for _, ln := range h.Lines {
					sig := " "
					if ln.Kind == "add" {
						sig = "+"
					} else if ln.Kind == "del" {
						sig = "-"
					}
					fmt.Fprintf(env.Stdout, "    %s%s\n", sig, ln.Text)
				}
			}
			return 0, nil
		}
	}
	return 1, fmt.Errorf("review file %q not found", targetPath)
}

func muxCmdReviewExpand(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux review expand", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var wsID, hunkIdx, lines, offset int
	var dir string
	fs.IntVar(&wsID, "w", 0, "workspace ID")
	fs.IntVar(&wsID, "workspace", 0, "workspace ID")
	fs.IntVar(&hunkIdx, "hunk", 0, "hunk index (0-based)")
	fs.StringVar(&dir, "direction", "both", "expansion direction: up|down|both")
	fs.IntVar(&lines, "lines", 15, "number of context lines to load")
	fs.IntVar(&offset, "offset", 0, "lines already expanded")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, errors.New("mux review expand requires <file>")
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := env.appClient(rd.SocketPath).Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{
		WorkspaceID: wsID,
		Path:        posArgs[0],
		HunkIndex:   hunkIdx,
		Direction:   dir,
		Lines:       lines,
		Offset:      offset,
	})
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, res)
	}
	for _, ln := range res.Above {
		fmt.Fprintf(env.Stdout, "%4d  %s\n", ln.NewLine, ln.Text)
	}
	for _, ln := range res.Below {
		fmt.Fprintf(env.Stdout, "%4d  %s\n", ln.NewLine, ln.Text)
	}
	return 0, nil
}

func muxCmdReviewDecide(g muxGlobalOpts, sub string, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("mux review "+sub, flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	var wsID int
	var hunkStr string
	var expectedRev uint64
	var expectedHash string
	fs.IntVar(&wsID, "w", 0, "workspace ID")
	fs.IntVar(&wsID, "workspace", 0, "workspace ID")
	fs.StringVar(&hunkStr, "hunk", "", "optional 0-based hunk index (omitting applies to entire file)")
	fs.Uint64Var(&expectedRev, "rev", 0, "optional expected file revision precondition")
	fs.StringVar(&expectedHash, "hash", "", "optional expected content hash precondition")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return 1, err
	}
	if len(posArgs) == 0 {
		return 1, fmt.Errorf("mux review %s requires <file>", sub)
	}
	action := sub + "_file"
	hunkIdx := 0
	if sub == "undo" {
		action = "undo_accept"
	} else if strings.TrimSpace(hunkStr) != "" {
		v, pErr := strconv.Atoi(strings.TrimSpace(hunkStr))
		if pErr != nil || v < 0 {
			return 1, fmt.Errorf("invalid --hunk %q", hunkStr)
		}
		hunkIdx = v
		action = sub + "_hunk"
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := env.appClient(rd.SocketPath).Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      wsID,
		Path:             posArgs[0],
		HunkIndex:        hunkIdx,
		Action:           action,
		ExpectedRevision: expectedRev,
		ExpectedHash:     expectedHash,
	})
	if err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, res)
	}
	fmt.Fprintf(env.Stdout, "%s: %s (%s)\n", res.Action, res.Path, res.Message)
	return 0, nil
}
