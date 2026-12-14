package agent

import (
	"context"
	"errors"
)

// IsCleanStop distinguishes a completed user stop, or a hook's continue:
// false, from cancellation joined with a cleanup or persistence failure.
// Adapters must display the latter.
func IsCleanStop(err error) bool {
	if err == nil {
		return false
	}
	if err == context.Canceled || err == ErrGracefulStop {
		return true
	}
	if _, ok := err.(*HookStopError); ok {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		children := joined.Unwrap()
		if len(children) == 0 {
			return false
		}
		for _, child := range children {
			if !IsCleanStop(child) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return IsCleanStop(wrapped.Unwrap())
	}
	return false
}

// IsHookStop reports whether err ended the turn because a hook replied
// continue: false. The turn ended as the hook asked, not as cancelled. A
// stop joined with a persistence failure is not clean, so it isn't one.
func IsHookStop(err error) bool {
	var stopped *HookStopError
	return IsCleanStop(err) && errors.As(err, &stopped)
}
