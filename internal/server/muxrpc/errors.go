package muxrpc

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// NotFoundControl constructs a not-found ControlError.
func NotFoundControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: msg}
}

// BusyControl constructs a busy ControlError.
func BusyControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlBusy, Message: msg}
}

// StaleControl constructs a stale-precondition ControlError.
func StaleControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlStale, Message: msg}
}

// ControlErrorWithPayload constructs a ControlError carrying a JSON payload.
func ControlErrorWithPayload(code, msg string, payload any) error {
	ce := &daemon.ControlError{Code: code, Message: msg}
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil {
			ce.Payload = raw
		}
	}
	return ce
}

// MapDomainError translates transport-free domain errors (e.g. *appport.AppError
// or context errors) into daemon wire *daemon.ControlError values while leaving
// existing *daemon.ControlError values and context.Canceled intact.
func MapDomainError(err error) error {
	if err == nil {
		return nil
	}
	var wte *WaitTimeoutError
	if errors.As(err, &wte) && wte != nil {
		return ControlErrorWithPayload(daemon.CodeControlTimeout, wte.Error(), waitResultToDTO(wte.Result))
	}
	var wce *appport.WorktreeChangedError
	if errors.As(err, &wce) && wce != nil {
		return ControlErrorWithPayload(daemon.CodeControlConflict, wce.Error(), wce.Current)
	}
	var ce *daemon.ControlError
	if errors.As(err, &ce) && ce != nil {
		return ce
	}
	var ae *appport.AppError
	if errors.As(err, &ae) && ae != nil {
		msg := ae.Message
		if msg == "" && ae.Cause != nil {
			msg = ae.Cause.Error()
		}
		code := daemon.CodeControlInvalid
		switch ae.Code {
		case appport.CodeNotFound:
			code = daemon.CodeControlNotFound
		case appport.CodeStalePrecondition:
			code = daemon.CodeControlStale
		case appport.CodeBusy:
			code = daemon.CodeControlBusy
		case appport.CodeTimeout:
			code = daemon.CodeControlTimeout
		case appport.CodeCancelled:
			if errors.Is(err, context.Canceled) {
				return context.Canceled
			}
			code = daemon.CodeControlCancelled
		case appport.CodeUnsupported:
			code = daemon.CodeControlUnsupported
		case appport.CodeUnavailable:
			code = daemon.CodeControlUnavailable
		case appport.CodeConflict:
			code = daemon.CodeControlConflict
		case appport.CodeAlreadyResolved:
			code = daemon.CodeControlAlreadyResolved
		case appport.CodeUnauthorized:
			code = daemon.CodeControlUnauthorized
		case appport.CodeInternal:
			code = daemon.CodeControlInternal
		case appport.CodeInvalidArgument:
			code = daemon.CodeControlInvalid
		}
		return &daemon.ControlError{Code: code, Message: msg}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &daemon.ControlError{Code: daemon.CodeControlTimeout, Message: err.Error()}
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return err
}

// ErrorMessage extracts the plain human-readable message from err without any
// AppError code prefix, matching legacy daemon.ControlError.Message wording.
func ErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var ce *daemon.ControlError
	if errors.As(err, &ce) && ce != nil {
		return ce.Error()
	}
	var ae *appport.AppError
	if errors.As(err, &ae) && ae != nil {
		if ae.Message != "" {
			return ae.Message
		}
		if ae.Cause != nil {
			return ae.Cause.Error()
		}
	}
	return err.Error()
}
