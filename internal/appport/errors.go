package appport

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrorCode classifies domain and transport errors identically across local
// in-process adapters and remote RPC clients.
type ErrorCode string

const (
	CodeInvalidArgument   ErrorCode = "invalid_argument"
	CodeNotFound          ErrorCode = "not_found"
	CodeConflict          ErrorCode = "conflict"
	CodeAlreadyResolved   ErrorCode = "already_resolved"
	CodeStalePrecondition ErrorCode = "stale_precondition"
	CodeBusy              ErrorCode = "busy"
	CodeUnauthorized      ErrorCode = "unauthorized"
	CodeUnavailable       ErrorCode = "unavailable"
	CodeTimeout           ErrorCode = "timeout"
	CodeCancelled         ErrorCode = "cancelled"
	CodeUnsupported       ErrorCode = "unsupported"
	CodeInternal          ErrorCode = "internal"
)

// AppError is a transport-free structured error shared by local and remote clients.
type AppError struct {
	Code    ErrorCode
	Message string
	Cause   error
}

func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Code, e.Cause)
	}
	return string(e.Code)
}

func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// NewError constructs an AppError with code and message.
func NewError(code ErrorCode, msg string) error {
	return &AppError{Code: code, Message: msg}
}

// WrapError wraps cause with an application-level ErrorCode.
func WrapError(code ErrorCode, msg string, cause error) error {
	if msg == "" && cause != nil {
		msg = cause.Error()
	}
	return &AppError{Code: code, Message: msg, Cause: cause}
}

// CodeOf extracts the structured ErrorCode from err (or "" if unclassified).
func CodeOf(err error) ErrorCode {
	var ae *AppError
	if errors.As(err, &ae) && ae != nil {
		return ae.Code
	}
	return ""
}

// IsCode reports whether err carries the given ErrorCode.
func IsCode(err error, code ErrorCode) bool {
	return CodeOf(err) == code
}

// ControlCodedError is implemented by wire control errors (such as
// *daemon.ControlError) to enable single-source mapping into *AppError without
// coupling internal/appport or internal/core to internal/daemon.
type ControlCodedError interface {
	error
	ControlCode() (code, message string, ok bool)
}

// AllErrorCodes returns a fresh slice of every canonical ErrorCode.
func AllErrorCodes() []ErrorCode {
	return []ErrorCode{
		CodeInvalidArgument,
		CodeNotFound,
		CodeConflict,
		CodeAlreadyResolved,
		CodeStalePrecondition,
		CodeBusy,
		CodeUnauthorized,
		CodeUnavailable,
		CodeTimeout,
		CodeCancelled,
		CodeUnsupported,
		CodeInternal,
	}
}

// WireCode returns the canonical daemon wire control error code for c.
func (c ErrorCode) WireCode() string {
	switch c {
	case CodeNotFound:
		return "not_found"
	case CodeConflict:
		return "conflict"
	case CodeAlreadyResolved:
		return "already_resolved"
	case CodeStalePrecondition:
		return "stale"
	case CodeBusy:
		return "busy"
	case CodeUnauthorized:
		return "unauthorized"
	case CodeUnavailable:
		return "unavailable"
	case CodeTimeout:
		return "timeout"
	case CodeCancelled:
		return "cancelled"
	case CodeUnsupported:
		return "unsupported"
	case CodeInternal:
		return "internal"
	case CodeInvalidArgument:
		return "invalid"
	default:
		return "invalid"
	}
}

// WireErrorCode translates a daemon wire control error code and message into a
// canonical application ErrorCode.
func WireErrorCode(code, message string) ErrorCode {
	switch code {
	case "not_found":
		return CodeNotFound
	case "conflict":
		return CodeConflict
	case "already_resolved":
		return CodeAlreadyResolved
	case "stale", "stale_precondition":
		return CodeStalePrecondition
	case "busy":
		if strings.Contains(strings.ToLower(message), "stale") {
			return CodeStalePrecondition
		}
		return CodeBusy
	case "unauthorized":
		return CodeUnauthorized
	case "unavailable":
		return CodeUnavailable
	case "timeout":
		return CodeTimeout
	case "cancelled":
		return CodeCancelled
	case "unsupported":
		return CodeUnsupported
	case "internal":
		return CodeInternal
	case "invalid", "invalid_argument":
		return CodeInvalidArgument
	default:
		return CodeInvalidArgument
	}
}

// MapControlError maps domain *AppError, wire ControlCodedError, and context
// deadline/cancellation errors into a canonical *AppError, falling back to
// fallbackCode for unclassified errors.
func MapControlError(err error, fallbackCode ErrorCode) error {
	if err == nil {
		return nil
	}
	var ae *AppError
	if errors.As(err, &ae) && ae != nil {
		return err
	}
	var ce ControlCodedError
	if errors.As(err, &ce) {
		if code, msg, ok := ce.ControlCode(); ok {
			return WrapError(WireErrorCode(code, msg), msg, err)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return WrapError(CodeTimeout, err.Error(), err)
	}
	if errors.Is(err, context.Canceled) {
		return WrapError(CodeCancelled, err.Error(), err)
	}
	return WrapError(fallbackCode, err.Error(), err)
}

// WorktreeChangedError indicates that uncommitted files in a worktree changed
// between user confirmation and worktree removal, carrying the updated snapshot.
type WorktreeChangedError struct {
	Message string
	Current WorktreeSnapshotResult
}

func (e *WorktreeChangedError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return fmt.Sprintf("uncommitted changes differ from confirmed state (%d change(s))", len(e.Current.Changes))
}

func (e *WorktreeChangedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return NewError(CodeConflict, e.Error())
}
