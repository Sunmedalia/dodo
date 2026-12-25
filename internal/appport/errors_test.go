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
		{"conflict", &fakeCodedErr{code: "conflict", msg: "exists"}, CodeConflict},
		{"already_resolved", &fakeCodedErr{code: "already_resolved", msg: "done"}, CodeAlreadyResolved},
		{"stale", &fakeCodedErr{code: "stale", msg: "out of date"}, CodeStalePrecondition},
		{"stale_precondition", &fakeCodedErr{code: "stale_precondition", msg: "rev mismatch"}, CodeStalePrecondition},
		{"busy_plain", &fakeCodedErr{code: "busy", msg: "running"}, CodeBusy},
		{"busy_stale", &fakeCodedErr{code: "busy", msg: "State is Stale"}, CodeStalePrecondition},
		{"unauthorized", &fakeCodedErr{code: "unauthorized", msg: "denied"}, CodeUnauthorized},
		{"unavailable", &fakeCodedErr{code: "unavailable", msg: "offline"}, CodeUnavailable},
		{"timeout", &fakeCodedErr{code: "timeout", msg: "timed out"}, CodeTimeout},
		{"cancelled", &fakeCodedErr{code: "cancelled", msg: "canceled"}, CodeCancelled},
		{"unsupported", &fakeCodedErr{code: "unsupported", msg: "no"}, CodeUnsupported},
		{"internal", &fakeCodedErr{code: "internal", msg: "boom"}, CodeInternal},
		{"invalid_default", &fakeCodedErr{code: "invalid", msg: "bad"}, CodeInvalidArgument},
		{"invalid_argument", &fakeCodedErr{code: "invalid_argument", msg: "bad arg"}, CodeInvalidArgument},
		{"unknown_wire_defaults_invalid", &fakeCodedErr{code: "something_else", msg: "weird"}, CodeInvalidArgument},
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

func TestErrorCodeRoundTripAndAppErrorSemantics(t *testing.T) {
	t.Parallel()

	codes := AllErrorCodes()
	if len(codes) != 12 {
		t.Fatalf("AllErrorCodes len = %d, want 12", len(codes))
	}
	seen := make(map[ErrorCode]bool, len(codes))
	seenWire := make(map[string]bool, len(codes))
	for _, code := range codes {
		if code == "" {
			t.Fatal("AllErrorCodes returned empty ErrorCode")
		}
		if seen[code] {
			t.Fatalf("duplicate ErrorCode %q in AllErrorCodes", code)
		}
		seen[code] = true

		wire := code.WireCode()
		if wire == "" {
			t.Fatalf("ErrorCode(%q).WireCode() returned empty string", code)
		}
		if seenWire[wire] {
			t.Fatalf("duplicate wire code %q for ErrorCode %q", wire, code)
		}
		seenWire[wire] = true

		if got := WireErrorCode(wire, "detail"); got != code {
			t.Fatalf("WireErrorCode(%q) = %q, want %q", wire, got, code)
		}
		if got := WireErrorCode(string(code), "detail"); got != code {
			t.Fatalf("WireErrorCode(string(%q)) = %q, want %q", code, got, code)
		}

		coded := &fakeCodedErr{code: wire, msg: "roundtrip-" + string(code)}
		mapped := MapControlError(coded, CodeInternal)
		if !IsCode(mapped, code) {
			t.Fatalf("MapControlError(wire=%q) code = %q, want %q", wire, CodeOf(mapped), code)
		}
		var unwrapped *fakeCodedErr
		if !errors.As(mapped, &unwrapped) || unwrapped != coded {
			t.Fatalf("expected mapped error to unwrap to original ControlCodedError")
		}
	}

	// Verify AllErrorCodes returns a defensive copy (immutability).
	codes[0] = "mutated"
	fresh := AllErrorCodes()
	if fresh[0] == "mutated" {
		t.Fatal("AllErrorCodes must return a defensive copy")
	}

	// Unknown ErrorCode maps to "invalid".
	if got := ErrorCode("custom_unknown").WireCode(); got != "invalid" {
		t.Fatalf("unknown ErrorCode.WireCode() = %q, want invalid", got)
	}

	// Nil and edge-case AppError formatting / unwrapping.
	var nilAE *AppError
	if nilAE.Error() != "" || nilAE.Unwrap() != nil {
		t.Fatalf("nil *AppError must have empty Error and nil Unwrap")
	}
	if CodeOf(nil) != "" || CodeOf(errors.New("plain")) != "" {
		t.Fatalf("unclassified errors must return empty ErrorCode")
	}
	cause := errors.New("root cause")
	wrapped := WrapError(CodeBusy, "", cause)
	if !errors.Is(wrapped, cause) || wrapped.Error() != "busy: root cause" {
		t.Fatalf("WrapError empty msg = %q unwrap=%v", wrapped.Error(), errors.Is(wrapped, cause))
	}
	codeOnly := &AppError{Code: CodeTimeout}
	if codeOnly.Error() != "timeout" {
		t.Fatalf("code-only AppError.Error() = %q, want timeout", codeOnly.Error())
	}
	causeOnly := &AppError{Code: CodeInternal, Cause: cause}
	if causeOnly.Error() != "internal: root cause" {
		t.Fatalf("cause-only AppError.Error() = %q, want internal: root cause", causeOnly.Error())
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
