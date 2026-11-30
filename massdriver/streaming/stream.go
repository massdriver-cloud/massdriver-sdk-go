package streaming

// Stream is one open subscription. Receive from C until it closes, then
// call Err to learn why it closed:
//
//	stream, err := c.Instances.StreamEvents(ctx, "ecomm-prod-database")
//	if err != nil {
//	    return err
//	}
//	for ev := range stream.C {
//	    // handle ev
//	}
//	if err := stream.Err(); err != nil {
//	    return err // the connection failed
//	}
//
// Err is nil when the caller cancelled the context or the server completed
// the subscription, and the connection's error otherwise.
//
// A lost connection does not close C. The stream subscribes again on a new
// connection and signals Resumed. Items the server sent while the
// connection was down are not delivered, so a caller that keeps state from
// the stream reads that state again when Resumed fires. Items received
// after the reconnect can arrive before the Resumed signal is read, so
// what the caller reads back can overlap them:
//
//	for {
//	    select {
//	    case ev, ok := <-stream.C:
//	        // handle ev
//	    case <-stream.Resumed:
//	        // fetch what may have changed during the gap
//	    }
//	}
type Stream[T any] struct {
	// C yields each item. It closes when the context is cancelled, the
	// server completes or refuses the subscription, or the connection
	// cannot be restored.
	C <-chan T

	// Resumed receives after the stream recovered from a lost connection.
	// It holds at most one signal, so several recoveries between reads
	// arrive as one. Nil for a stream that never resumes, such as one
	// made with [New].
	Resumed <-chan struct{}

	err func() error
}

// New returns a Stream that yields from c. err reports why c closed and is
// called only through [Stream.Err]. A nil err always reports nil, which
// suits fakes in tests.
func New[T any](c <-chan T, err func() error) *Stream[T] {
	return &Stream[T]{C: c, err: err}
}

// Err reports why C closed. Call it after C has closed; before that its
// result is not final.
func (s *Stream[T]) Err() error {
	if s.err == nil {
		return nil
	}
	return s.err()
}
