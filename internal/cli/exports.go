package cli

import (
	"context"
	"flag"

	"dodo/internal/daemon"
	group "dodo/internal/group/proto"
)

// MuxExitTimeout is the exit code returned when `mux wait` / `hook` times out.
const MuxExitTimeout = muxExitTimeout

// MuxGlobalOpts holds global flags shared by mux/group/hook/inbox/mcp subcommands.
type MuxGlobalOpts = muxGlobalOpts

// MuxCLIEnv captures stdio streams for CLI execution and integration testing.
type MuxCLIEnv = muxCLIEnv

// RunMuxWithEnv executes `dodo mux ...` against the provided stdio environment.
func RunMuxWithEnv(args []string, env MuxCLIEnv) (int, error) {
	return runMuxCLIWithEnv(args, env)
}

// RunGroupWithGlobals executes `dodo group ...` using pre-parsed global options.
func RunGroupWithGlobals(g MuxGlobalOpts, args []string, env MuxCLIEnv) (int, error) {
	return runGroupCLIWithGlobals(g, args, env)
}

// RunHookWithEnv executes `dodo hook ...` against the provided stdio environment.
func RunHookWithEnv(args []string, env MuxCLIEnv) (int, error) {
	return runHookCLIWithEnv(args, env)
}

// RunMCPWithGlobals executes `dodo mcp ...` using pre-parsed global options.
func RunMCPWithGlobals(g MuxGlobalOpts, args []string, env MuxCLIEnv) (int, error) {
	return runMCPCLIWithGlobals(g, args, env)
}

// RunMCPWithContext executes `dodo mcp ...` bound to ctx.
func RunMCPWithContext(ctx context.Context, g MuxGlobalOpts, args []string, env MuxCLIEnv) (int, error) {
	return runMCPCLIWithContext(ctx, g, args, env)
}

// MuxCmdEvents executes `dodo mux events ...`.
func MuxCmdEvents(g MuxGlobalOpts, args []string, env MuxCLIEnv) (int, error) {
	return muxCmdEvents(g, args, env)
}

// NewGroupFlagSet constructs a flag set preconfigured for group CLI parsing.
func NewGroupFlagSet(name string, g MuxGlobalOpts) (*flag.FlagSet, *MuxGlobalOpts) {
	return newGroupFlagSet(name, g)
}

// BindRoundPolicy attaches group round-policy flags to fs.
func BindRoundPolicy(fs *flag.FlagSet, patch *group.PolicyPatch) {
	bindRoundPolicy(fs, patch)
}

// MergeHookPayload normalizes a hook event payload map for CLI/integration tests.
func MergeHookPayload(req *daemon.MuxHookRequest, raw []byte) {
	mergeHookPayload(req, raw)
}
