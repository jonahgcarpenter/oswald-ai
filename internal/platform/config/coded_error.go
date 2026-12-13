package config

import (
	"errors"
	"regexp"
)

var errorCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// CodedError classifies a domain failure with a stable code while keeping a
// fixed developer-owned message. It never carries user content, paths, or
// values: only the Code is ever emitted to logs via ErrorCode, never the
// message text. Codes are lowercase snake_case, area-prefixed
// (for example "session_turn_text"), so Loki grouping by error_code stays
// meaningful across packages.
type CodedError struct {
	// Code is the fixed classification emitted as error_code.
	Code string
	// Message is fixed developer-owned text. It is never logged.
	Message string
}

// NewCodedError builds a CodedError. Both arguments are compile-time
// literals at the call site. An invalid code panics so misuse fails fast in
// tests instead of surfacing as unknown_error in production.
func NewCodedError(code, message string) *CodedError {
	if !errorCodeRE.MatchString(code) {
		panic("invalid error code: " + code)
	}
	return &CodedError{Code: code, Message: message}
}

// Error returns the fixed message. Callers must not interpolate user content;
// use %w wrapping around a sentinel so ErrorCode still classifies it.
func (e *CodedError) Error() string {
	if e == nil || e.Message == "" {
		return "invalid operation"
	}
	return e.Message
}

// AsCodedError exposes the classification without reading error text.
func AsCodedError(err error) (*CodedError, bool) {
	var target *CodedError
	if !errors.As(err, &target) || target == nil || !errorCodeRE.MatchString(target.Code) {
		return nil, false
	}
	return target, true
}
