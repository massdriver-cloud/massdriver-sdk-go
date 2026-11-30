package absinthe

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Subscription is an open Absinthe subscription. Iterate Data until it
// closes, then check Err() for the failure cause (nil means clean
// termination).
type Subscription struct {
	// ID is the subscriptionId returned by Absinthe (also the Phoenix topic
	// on which subsequent subscription:data frames arrive).
	ID string

	// Data yields the raw `data` payload of each subscription:data frame
	// (the inner contents of `result.data`, with no envelope). Closed when
	// the socket dies, the subscription is closed, or the server completes.
	Data <-chan json.RawMessage

	socket   *Socket
	route    *subscriber
	closed   chan struct{}
	closeOne sync.Once
}

// Subscribe pushes a GraphQL subscription document on the Absinthe control
// channel and registers the resulting subscriptionId for routing.
func (s *Socket) Subscribe(ctx context.Context, query string, variables map[string]any) (*Subscription, error) {
	docPayload := struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables,omitempty"`
	}{Query: query, Variables: variables}
	body, err := json.Marshal(docPayload)
	if err != nil {
		return nil, fmt.Errorf("absinthe subscribe: marshal doc: %w", err)
	}

	ref := s.refID()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, s.closedErr()
	}
	s.docRefs[ref] = ""
	s.mu.Unlock()
	resp, err := s.push(ctx, &s.joinRef, ref, controlTopic, "doc", body)
	s.mu.Lock()
	registered := s.docRefs[ref]
	delete(s.docRefs, ref)
	s.mu.Unlock()
	if err != nil {
		if registered != "" {
			// The reply registered a route as push gave up. Nobody will
			// read it, so end it here and on the server.
			s.endSubscription(registered, nil)
			go s.unsubscribe(context.WithoutCancel(ctx), registered)
		}
		return nil, err
	}
	if resp.status != "ok" {
		// Absinthe replies with an error only for the document itself:
		// a failed authorization check, a missing subject, or an invalid
		// query. A pod that is shutting down drops the control channel
		// instead of replying.
		return nil, fmt.Errorf("%w: status=%s response=%s", ErrRefused, resp.status, string(resp.response))
	}
	if resp.route == nil {
		return nil, fmt.Errorf("absinthe subscribe: server returned no subscriptionId (response=%s)", string(resp.response))
	}
	route := resp.route
	id := subscriptionID(resp.status, resp.response)

	out := make(chan json.RawMessage, cap(route.ch))
	closed := make(chan struct{})

	go func() {
		defer close(out)
		for payload := range route.ch {
			data, ok := extractData(payload)
			if !ok {
				continue
			}
			select {
			case out <- data:
			case <-s.done:
				return
			case <-closed:
				return
			}
		}
	}()

	return &Subscription{
		ID:     id,
		Data:   out,
		socket: s,
		route:  route,
		closed: closed,
	}, nil
}

// Close unsubscribes on the server side and stops routing data to this
// Subscription's channel. Safe to call multiple times and from multiple
// goroutines.
func (sub *Subscription) Close() error {
	sub.closeOne.Do(func() {
		close(sub.closed)
		sub.socket.unsubscribe(context.Background(), sub.ID)
		sub.socket.endSubscription(sub.ID, nil)
	})
	return nil
}

// unsubscribe asks the server to stop subscription id. It is best-effort:
// errors are ignored, since the server may already have dropped the
// subscription or the socket may be closing. parent must not be cancelled
// already; the push is bounded by the reply timeout.
func (s *Socket) unsubscribe(parent context.Context, id string) {
	body, _ := json.Marshal(struct {
		SubscriptionID string `json:"subscriptionId"`
	}{SubscriptionID: id})
	ctx, cancel := context.WithTimeout(parent, replyTimeout)
	defer cancel()
	ref := s.refID()
	_, _ = s.push(ctx, &s.joinRef, ref, controlTopic, "unsubscribe", body)
}

// Err returns why the subscription ended, valid once Data has closed: nil
// when it was closed with [Subscription.Close] or the server completed it,
// the server's error when the server ended it with an error, and the
// socket's error (or [ErrSocketClosed]) when the socket died.
func (sub *Subscription) Err() error {
	return sub.socket.subscriptionErr(sub.route)
}

// extractData unwraps an Absinthe subscription:data payload to its inner
// data object. Returns false if the payload is malformed or has only errors.
func extractData(payload json.RawMessage) (json.RawMessage, bool) {
	var env struct {
		Result struct {
			Data   json.RawMessage `json:"data"`
			Errors json.RawMessage `json:"errors"`
		} `json:"result"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return nil, false
	}
	if len(env.Result.Data) == 0 || string(env.Result.Data) == "null" {
		return nil, false
	}
	return env.Result.Data, true
}
