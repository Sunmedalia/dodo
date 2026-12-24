package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func printInboxDeliveryRecord(w io.Writer, rec *daemon.MuxInboxDeliveryRecord) {
	if w == nil || rec == nil {
		return
	}
	line := fmt.Sprintf("%s  state=%s  attempts=%d", rec.DisplayID, rec.State, rec.Attempts)
	if rec.RunID != "" {
		line += "  run=" + rec.RunID
	}
	if rec.Target != "" {
		line += "  target=" + rec.Target
	}
	if rec.LastError != "" {
		line += "  err=" + rec.LastError
	}
	fmt.Fprintln(w, line)
}

func inboxCmdDelivery(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox delivery", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	rest, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return 1, errors.New("usage: dodo inbox delivery <message-id>")
	}
	code, num, err := inbox.ParseMessageRef(rest[0])
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxInboxResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:     "delivery",
		MessageID:  num,
		MessageRef: code,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	printInboxDeliveryRecord(env.Stdout, resp.Delivery)
	return 0, nil
}

func inboxCmdPendingRetries(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox pending-retries", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	_, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxInboxResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action: "pending_retries",
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	if len(resp.Deliveries) == 0 {
		fmt.Fprintln(env.Stdout, "no pending inbox schedule retries")
		return 0, nil
	}
	for i := range resp.Deliveries {
		printInboxDeliveryRecord(env.Stdout, &resp.Deliveries[i])
	}
	return 0, nil
}

func inboxCmdRetrySchedule(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox retry-schedule", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	rest, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return 1, errors.New("usage: dodo inbox retry-schedule <message-id>")
	}
	code, num, err := inbox.ParseMessageRef(rest[0])
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp daemon.MuxInboxResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:     "retry_schedule",
		MessageID:  num,
		MessageRef: code,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	printInboxDeliveryRecord(env.Stdout, resp.Delivery)
	return 0, nil
}

func inboxCmdComplete(g muxGlobalOpts, args []string, env muxCLIEnv) (int, error) {
	fs := flag.NewFlagSet("inbox complete", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	bindCommonMuxFlags(fs, &g)
	rest, helped, err := parseInboxFlags(fs, args, env.Stdout)
	if err != nil {
		return 1, err
	}
	if helped {
		return 0, nil
	}
	if len(rest) != 1 || strings.TrimSpace(rest[0]) == "" {
		return 1, errors.New("usage: dodo inbox complete <message-id>")
	}
	code, num, err := inbox.ParseMessageRef(rest[0])
	if err != nil {
		return 1, err
	}
	rd, err := resolveMuxDaemonWithEnv(g, env)
	if err != nil {
		return 1, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp daemon.MuxInboxResponse
	if err := env.client().Control(ctx, rd.SocketPath, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:     "complete",
		MessageID:  num,
		MessageRef: code,
	}, &resp); err != nil {
		return 1, err
	}
	if g.JSON {
		return 0, writeJSON(env.Stdout, resp)
	}
	printInboxDeliveryRecord(env.Stdout, resp.Delivery)
	return 0, nil
}
