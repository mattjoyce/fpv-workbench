package anam

import (
	"errors"
	"fmt"
	"strings"
)

// The kinds of failure a caller can tell apart with errors.Is.
var (
	// ErrNotAnswering means Anam could not be reached, did not answer in time, or
	// answered that it cannot read its ledger (502, 503 or 504).
	ErrNotAnswering = errors.New("anam is not answering")
	// ErrTokenMissing means the token file is absent, unreadable or empty.
	ErrTokenMissing = errors.New("anam token is missing")
	// ErrTokenRefused means Anam answered 401 or 403 to the token it was sent.
	ErrTokenRefused = errors.New("anam refused the token")
	// ErrUnexpected means Anam answered, but not with what /v1 promises: an
	// unknown status code, a body that is not the expected JSON, a watermark that
	// moved, or a list that cannot be proved whole.
	ErrUnexpected = errors.New("anam gave an unexpected response")
	// ErrTooLarge means a window could not be narrowed any further and Anam still
	// refused it with 413. The read fails; it never returns a short list.
	ErrTooLarge = errors.New("anam answer is too large to read in pieces")
)

// Error is one failed call. Kind is one of the Err values above. Neither Detail
// nor Err ever holds the token.
type Error struct {
	Kind   error
	Op     string // the call, such as "GET /v1/timeline"
	Status int    // the HTTP status, when Anam answered
	Code   string // Anam's own error code, such as cursor_invalid
	Detail string
	Err    error // the cause, such as a context deadline
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Kind.Error())
	if e.Op != "" {
		fmt.Fprintf(&b, " (%s", e.Op)
		if e.Status != 0 {
			fmt.Fprintf(&b, ", HTTP %d", e.Status)
		}
		b.WriteString(")")
	}
	if e.Code != "" {
		b.WriteString(": " + e.Code)
	}
	if e.Detail != "" {
		b.WriteString(": " + e.Detail)
	}
	return b.String()
}

// Unwrap lets errors.Is match both the kind and the cause.
func (e *Error) Unwrap() []error {
	if e.Err == nil {
		return []error{e.Kind}
	}
	return []error{e.Kind, e.Err}
}

func unexpected(op, format string, args ...any) *Error {
	return &Error{Kind: ErrUnexpected, Op: op, Detail: fmt.Sprintf(format, args...)}
}
