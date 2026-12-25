package appport

import (
	"context"
	"errors"
	"testing"
)

type fakeCodedErr struct {
	code string
	msg  string
}

func (f *fakeCodedErr) Error() string {
	if f == nil {
		return ""
	}
	return f.msg
}

func (f *fakeCodedErr) ControlCode() (string, string, bool) {
	if f == nil {
		return "", "", false
	}
	return f.code, f.msg, true
}

func TestMapControlErrorMappings(t *testing.T) {
	t.Parallel()

	if err := MapControlError(nil, CodeInternal); err != nil {
		t.Fatalf("nil error mapped to %v", err)
	}

	existing := NewError(CodeConflict, "already exists")
	if got := MapControlError(existing, CodeUnavailable); got != existing {
		t.Fatalf("existing AppError should pass through unchanged, got %v", got)
	}

	cases := []struct {
		name string
		err  error
		want ErrorCode
	}{
		{"not_found", &fakeCodedErr{code: "not_found", msg: "missing"}, CodeNotFound},
		{"stale", &fakeCodedErr{code: "stale", msg: "out of date"}, CodeStalePrecondition},
		{"busy_plain", &fakeCodedErr{code: "busy", msg: "running"}, CodeBusy},
		{"busy_stale", &fakeCodedErr{code: "busy", msg: "State is Stale"}, CodeStalePrecondition},
		{"timeout", &fakeCodedErr{code: "timeout", msg: "timed out"}, CodeTimeout},
		{"cancelled", &fakeCodedErr{code: "cancelled", msg: "canceled"}, CodeCancelled},
		{"unsupported", &fakeCodedErr{code: "unsupported", msg: "no"}, CodeUnsupported},
		{"internal", &fakeCodedErr{code: "internal", msg: "boom"}, CodeInternal},
		{"invalid_default", &fakeCodedErr{code: "invalid", msg: "bad"}, CodeInvalidArgument},
		{"ctx_deadline", context.DeadlineExceeded, CodeTimeout},
		{"ctx_canceled", context.Canceled, CodeCancelled},
		{"typed_nil_coded", (*fakeCodedErr)(nil), CodeUnavailable},
		{"plain_fallback", errors.New("dial failed"), CodeUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MapControlError(tc.err, CodeUnavailable)
			if !IsCode(got, tc.want) {
				t.Fatalf("MapControlError(%v) code = %q, want %q", tc.err, CodeOf(got), tc.want)
			}
		})
	}

	localFallback := MapControlError(errors.New("boom"), CodeInternal)
	if !IsCode(localFallback, CodeInternal) {
		t.Fatalf("expected CodeInternal fallback, got %q", CodeOf(localFallback))
	}
}

func TestDaemonShutdownRefusedError(t *testing.T) {
	t.Parallel()

	var nilErr *DaemonShutdownRefusedError
	if nilErr.Error() != "" {
		t.Fatalf("nil error string = %q, want empty", nilErr.Error())
	}
	empty := &DaemonShutdownRefusedError{}
	if empty.Error() != ErrDaemonShutdownRefused.Error() {
		t.Fatalf("empty error string = %q, want %q", empty.Error(), ErrDaemonShutdownRefused.Error())
	}
	if !errors.Is(empty, ErrDaemonShutdownRefused) {
		t.Fatal("expected empty DaemonShutdownRefusedError to unwrap to ErrDaemonShutdownRefused")
	}
	custom := &DaemonShutdownRefusedError{Message: "2 clients attached"}
	if custom.Error() != "2 clients attached" {
		t.Fatalf("custom error string = %q", custom.Error())
	}
	if !errors.Is(custom, ErrDaemonShutdownRefused) {
		t.Fatal("expected custom DaemonShutdownRefusedError to unwrap to ErrDaemonShutdownRefused")
	}
}
