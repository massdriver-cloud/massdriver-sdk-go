// Package stream holds the shared plumbing every domain-level Stream*
// method sits on top of: subscribing on the client's shared Absinthe
// socket, decoding each frame, recording why the stream ended, and tying
// teardown to the caller's context.
//
// The package is internal — external callers consume it indirectly
// through e.g. instances.Service.StreamEvents.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/absinthe"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/internal/client"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/platform/types"
	"github.com/massdriver-cloud/massdriver-sdk-go/massdriver/streaming"
)

// Events is [Frames] for the lifecycle-event subscriptions, whose frames
// decode to a [types.Event] variant.
//
// unpack reads the `__typename` inside the frame body and returns the
// matching concrete [types.Event]. Frames with an unknown __typename (or
// malformed JSON) are skipped without tearing down the stream.
func Events(
	ctx context.Context,
	c *client.Client,
	opName, query string,
	vars map[string]any,
	unpack func(json.RawMessage) (types.Event, bool),
) (*streaming.Stream[types.Event], error) {
	return Frames(ctx, c, opName, query, vars, unpack)
}

// ReconnectWindow is how long [Frames] keeps trying to open a lost
// subscription again before it ends the stream with the error. A server
// rollout replaces every API pod within about a minute.
var ReconnectWindow = 2 * time.Minute

// reconnectBackoff is the wait before each attempt to open a lost
// subscription again; the last entry repeats.
var reconnectBackoff = []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 5 * time.Second}

// Frames subscribes on c's shared socket, decodes each frame via unpack,
// and forwards successful unpacks on the returned stream. Frames that
// unpack rejects are skipped.
//
// When the socket closes under the subscription, Frames subscribes again
// on a new socket and keeps the stream open, then signals the stream's
// Resumed channel: frames the server sent during the gap are lost. It
// tries for [ReconnectWindow] before giving up.
//
// The stream closes when ctx is cancelled, the server completes the
// subscription, the server refuses it, or reconnecting gives up; its Err
// is nil in the first two cases and the cause in the others.
//
// opName labels the operation for error wrapping (e.g. "instance events
// for inst-abc"). The subscription is closed and the socket released
// automatically — callers only own the returned stream.
func Frames[T any](
	ctx context.Context,
	c *client.Client,
	opName, query string,
	vars map[string]any,
	unpack func(json.RawMessage) (T, bool),
) (*streaming.Stream[T], error) {
	sub, release, err := c.Subscribe(ctx, query, vars)
	if err != nil {
		if errors.Is(err, streaming.ErrRequiresPAT) {
			return nil, err
		}
		return nil, fmt.Errorf("subscribe to %s: %w", opName, err)
	}

	var (
		mu     sync.Mutex
		endErr error
	)
	setErr := func(err error) {
		mu.Lock()
		endErr = err
		mu.Unlock()
	}
	out := make(chan T, cap(sub.Data))
	resumed := make(chan struct{}, 1)
	window := ReconnectWindow
	// end unsubscribes and releases the socket.
	end := func(sub *absinthe.Subscription, release func()) {
		_ = sub.Close()
		release()
	}
	go func() {
		defer close(out)
		for {
			var raw json.RawMessage
			select {
			case r, ok := <-sub.Data:
				if !ok {
					lost := sub.Err()
					end(sub, release)
					if ctx.Err() != nil {
						return
					}
					if !errors.Is(lost, absinthe.ErrSocketClosed) {
						setErr(lost)
						return
					}
					next, nextRelease, resubErr := resubscribe(ctx, c, query, vars, window)
					if resubErr != nil {
						if ctx.Err() == nil {
							setErr(fmt.Errorf("resubscribe to %s after %w: %w", opName, lost, resubErr))
						}
						return
					}
					sub, release = next, nextRelease
					select {
					case resumed <- struct{}{}:
					default:
					}
					continue
				}
				raw = r
			case <-ctx.Done():
				end(sub, release)
				return
			}
			ev, ok := unpack(raw)
			if !ok {
				continue
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				end(sub, release)
				return
			}
		}
	}()

	s := streaming.New(out, func() error {
		mu.Lock()
		defer mu.Unlock()
		return endErr
	})
	s.Resumed = resumed
	return s, nil
}

// resubscribe opens the subscription again, with backoff, until it
// succeeds, the server refuses it, ctx ends, or window passes.
func resubscribe(ctx context.Context, c *client.Client, query string, vars map[string]any, window time.Duration) (*absinthe.Subscription, func(), error) {
	deadline := time.Now().Add(window)
	var lastErr error
	for attempt := 0; ; attempt++ {
		wait := reconnectBackoff[min(attempt, len(reconnectBackoff)-1)]
		if attempt > 0 && time.Now().Add(wait).After(deadline) {
			return nil, nil, fmt.Errorf("gave up after %s: %w", window, lastErr)
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
		// Bound one attempt by the deadline too: a dial plus its join
		// reply can take far longer than the backoff.
		attemptCtx, cancel := context.WithDeadline(ctx, deadline)
		sub, release, err := c.Subscribe(attemptCtx, query, vars)
		cancel()
		if err == nil {
			return sub, release, nil
		}
		if errors.Is(err, absinthe.ErrRefused) || ctx.Err() != nil {
			return nil, nil, err
		}
		lastErr = err
	}
}

// Typename extracts the __typename field from a subscription frame's
// inner body. Returns "" if the frame is malformed or has no
// __typename selection — callers treat that as a skip.
func Typename(body json.RawMessage) string {
	var probe struct {
		Typename string `json:"__typename"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return ""
	}
	return probe.Typename
}
