package daemon

import "context"

type controlPeerPIDKey struct{}

// WithControlPeerPID attaches the Unix domain socket peer PID to ctx.
func WithControlPeerPID(ctx context.Context, pid int) context.Context {
	if ctx == nil || pid <= 0 {
		return ctx
	}
	return context.WithValue(ctx, controlPeerPIDKey{}, pid)
}

// ControlPeerPID returns the Unix domain socket peer PID attached to ctx, or 0.
func ControlPeerPID(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	pid, _ := ctx.Value(controlPeerPIDKey{}).(int)
	return pid
}
