package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// DefaultStreamIdleTimeout ends a response stream that went silent after it
// started. The wait for the first byte is not counted: a long prompt can
// take minutes to process, and the request timeout bounds that wait.
const DefaultStreamIdleTimeout = 2 * time.Minute

// errStreamIdle marks a stream that stopped sending; the request is retried.
var errStreamIdle = errors.New("model stream went idle")

// streamIdleError reports how long the stream was silent.
type streamIdleError struct{ after time.Duration }

func (e streamIdleError) Error() string {
	return fmt.Sprintf("the model stopped sending for %s mid-response", e.after)
}

func (e streamIdleError) Unwrap() error { return errStreamIdle }

// idleReader cancels its request once the body has sent data and then
// stays silent for timeout.
type idleReader struct {
	body    io.Reader
	timeout time.Duration
	cancel  context.CancelCauseFunc

	mu    sync.Mutex
	timer *time.Timer
}

func newIdleReader(body io.Reader, timeout time.Duration, cancel context.CancelCauseFunc) *idleReader {
	return &idleReader{body: body, timeout: timeout, cancel: cancel}
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 && r.timeout > 0 {
		r.mu.Lock()
		if r.timer == nil {
			r.timer = time.AfterFunc(r.timeout, func() { r.cancel(streamIdleError{after: r.timeout}) })
		} else {
			r.timer.Reset(r.timeout)
		}
		r.mu.Unlock()
	}
	return n, err
}

// stop disarms the timer once the stream is done.
func (r *idleReader) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
	}
}

// idleCause returns the idle error when the watcher ended the stream, and
// err otherwise.
func idleCause(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if cause := context.Cause(ctx); errors.Is(cause, errStreamIdle) {
		return cause
	}
	return err
}
