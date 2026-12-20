// Package silence bounds how long a model endpoint may send nothing, which is a hang, and never how long a call may take.
package silence

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Error is the cause a call fails with when its endpoint sent nothing for the bound.
type Error struct {
	Bound time.Duration
}

func (e *Error) Error() string {
	return fmt.Sprintf("the endpoint was silent: nothing was received for %s, the longest silence allowed", e.Bound)
}

// Watch cancels the context its requests run under once nothing has been received for the bound.
type Watch struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	bound  time.Duration
}

// Begin starts a watch under parent, its clock running from now so that the wait for the first byte is covered.
func Begin(parent context.Context, bound time.Duration) *Watch {
	ctx, cancel := context.WithCancelCause(parent)
	watch := &Watch{ctx: ctx, cancel: cancel, bound: bound}
	watch.timer = time.AfterFunc(bound, func() { cancel(&Error{Bound: bound}) })
	return watch
}

// End stops the watch and releases its context.
func (w *Watch) End() {
	w.timer.Stop()
	w.cancel(nil)
}

// Do sends req on client under the watch and returns a response whose body restarts the clock with every byte it delivers.
func (w *Watch) Do(client *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := client.Do(req.WithContext(w.ctx))
	if err != nil {
		return nil, w.Cause(err)
	}
	w.timer.Reset(w.bound)
	resp.Body = &body{ReadCloser: resp.Body, watch: w}
	return resp, nil
}

// Cause returns the silence error where the watch fired and err otherwise.
func (w *Watch) Cause(err error) error {
	var silent *Error
	if errors.As(context.Cause(w.ctx), &silent) {
		return silent
	}
	return err
}

type body struct {
	io.ReadCloser
	watch *Watch
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.watch.timer.Reset(b.watch.bound)
	}
	if err != nil && err != io.EOF {
		err = b.watch.Cause(err)
	}
	return n, err
}
