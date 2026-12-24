package appport

import (
	"errors"
	"fmt"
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
