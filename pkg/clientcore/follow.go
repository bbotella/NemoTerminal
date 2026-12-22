// Copyright 2026 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package clientcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bbotella/NemoTerminal/pkg/proto"
)

// A Follower keeps up with one session for a client that shows it: the
// latest session view and block list, refetched when the session's events
// say they changed. When the connection drops it dials again with its
// reconnect token (SRV-CLIENT-005), attaches again and refetches, until it
// is closed or the session is gone (TUI-OPEN-003).

// FollowStatus says where a Follower is.
type FollowStatus int

const (
	// Following: connected and attached; View and Blocks are current.
	Following FollowStatus = iota
	// Reconnecting: the connection dropped; View and Blocks are the last
	// known ones.
	Reconnecting
	// Ended: the session is gone, or the follower was closed. Nothing
	// more will change.
	Ended
)

func (s FollowStatus) String() string {
	return [...]string{"following", "reconnecting", "ended"}[s]
}

// BlockInfo is one block of a session as session.list_blocks gives it.
type BlockInfo struct {
	BlockID     string `json:"block_id"`
	Label       string `json:"label"`
	CreatorName string `json:"creator_name"`
	Flavor      string `json:"flavor"`
	HostID      string `json:"host_id"`
	Placement   string `json:"placement,omitempty"` // "placed" or "detached"
	WindowID    string `json:"window_id,omitempty"`
	Owner       string `json:"owner,omitempty"`
}

// SessionState is what a Follower knows of its session at one moment.
type SessionState struct {
	Status FollowStatus
	// SessionID is the session followed; Switch changes it.
	SessionID string
	View      *View
	Blocks    []BlockInfo
	// Conn is the current connection; nil unless Following. It changes
	// when the follower reconnects.
	Conn *Conn
	// Epoch counts connections: it goes up each time a new one is
	// attached, so whoever opened data streams on the old one knows to
	// open them again.
	Epoch int
	// Resumed reports whether the current connection took back the client
	// of the one before it (false for the first connection).
	Resumed bool
	// Err is why the follower is reconnecting, or why it ended (nil when
	// it was closed).
	Err error
}

// FollowOptions tunes a Follower.
type FollowOptions struct {
	// Timeout bounds each call and each dial; default 10 s.
	Timeout time.Duration
	// RetryMin and RetryMax bound the wait between reconnection attempts,
	// which doubles from one to the other; defaults 250 ms and 10 s.
	RetryMin, RetryMax time.Duration
	// OnEvent, when set, is called with every event the follower reads,
	// on its own goroutine, after it has acted on the event.
	OnEvent func(Event)
}

// Follower follows a session. Use Follow to make one.
type Follower struct {
	sid  string
	opts FollowOptions

	mu    sync.Mutex
	state SessionState

	updates  chan SessionState
	switches chan switchReq
	cancel   context.CancelFunc
	done     chan struct{}
}

type switchReq struct {
	sid  string
	done chan error
}

// ErrFollowerClosed is returned by Switch once the follower has ended.
var ErrFollowerClosed = errors.New("the follower has ended")

// ErrSessionGone is the Err of a follower whose session was destroyed.
var ErrSessionGone = errors.New("the session is gone")

// Follow attaches c to session sid, reads its view and blocks and follows
// it until ctx ends, Close is called or the session is gone. The follower
// owns c from then on, and closes it. An error means the first attach
// failed; c is closed.
func Follow(ctx context.Context, c *Conn, sid string, opts FollowOptions) (*Follower, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.RetryMin <= 0 {
		opts.RetryMin = 250 * time.Millisecond
	}
	if opts.RetryMax < opts.RetryMin {
		opts.RetryMax = max(10*time.Second, opts.RetryMin)
	}
	f := &Follower{sid: sid, opts: opts, updates: make(chan SessionState, 1), switches: make(chan switchReq), done: make(chan struct{})}
	st, err := f.attach(ctx, c)
	if err != nil {
		c.Close()
		return nil, err
	}
	st.Epoch = 1
	f.state = st
	ctx, f.cancel = context.WithCancel(ctx)
	go f.run(ctx)
	return f, nil
}

// State returns what the follower knows now.
func (f *Follower) State() SessionState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

// Updates delivers the state each time it changes. It holds only the
// latest state: a reader that falls behind skips the ones in between. It
// is closed once the follower has ended.
func (f *Follower) Updates() <-chan SessionState { return f.updates }

// Switch follows session sid instead, on the same connection: it attaches
// to sid, publishes its view and blocks (Epoch stays, as the connection
// does) and stops following the old session. On an error the follower
// keeps the session it had. While the follower is reconnecting, Switch
// waits for it, as long as ctx allows.
func (f *Follower) Switch(ctx context.Context, sid string) error {
	req := switchReq{sid: sid, done: make(chan error, 1)}
	select {
	case f.switches <- req:
	case <-f.done:
		return ErrFollowerClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// switchTo carries out a Switch on c, from the follow loop.
func (f *Follower) switchTo(ctx context.Context, c *Conn, sid string) error {
	if sid == f.sid {
		return nil
	}
	old := f.sid
	f.sid = sid
	st, err := f.attach(ctx, c)
	if err != nil {
		f.sid = old
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, f.opts.Timeout)
	_ = c.Call(cctx, "session.detach", map[string]string{"session_id": old}, nil)
	cancel()
	f.publish(func(s *SessionState) {
		epoch := s.Epoch
		*s = st
		s.Epoch = epoch
	})
	return nil
}

// Close stops following and closes the connection.
func (f *Follower) Close() {
	f.cancel()
	<-f.done
}

func (f *Follower) publish(change func(*SessionState)) {
	f.mu.Lock()
	change(&f.state)
	st := f.state
	f.mu.Unlock()
	select {
	case <-f.updates: // drop the one nobody read yet
	default:
	}
	f.updates <- st
}

func (f *Follower) run(ctx context.Context) {
	defer close(f.done)
	defer close(f.updates)
	c := f.State().Conn
	for {
		err := f.follow(ctx, c)
		c.Close()
		if ctx.Err() != nil || errors.Is(err, ErrSessionGone) {
			if ctx.Err() != nil {
				err = nil
			}
			f.publish(func(s *SessionState) { s.Status, s.Conn, s.Err = Ended, nil, err })
			return
		}
		f.publish(func(s *SessionState) { s.Status, s.Conn, s.Err = Reconnecting, nil, err })
		if c, err = f.reconnect(ctx, c); err != nil {
			f.publish(func(s *SessionState) { s.Status, s.Conn, s.Err = Ended, nil, errOrNil(ctx, err) })
			return
		}
	}
}

func errOrNil(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// follow reads c's events until it drops, the session is gone or ctx
// ends, refetching what they say changed.
func (f *Follower) follow(ctx context.Context, c *Conn) error {
	events := c.Events()
	for {
		var ev Event
		var ok bool
		select {
		case <-ctx.Done():
			return ctx.Err()
		case req := <-f.switches:
			req.done <- f.switchTo(ctx, c, req.sid)
			continue
		case ev, ok = <-events:
		}
		if !ok {
			return f.dropped(c)
		}
		// Act once on everything that has arrived.
		var needView, needBlocks, gone bool
		batch := []Event{ev}
		for more := true; more; {
			select {
			case ev, ok = <-events:
				if !ok {
					more = false
					break
				}
				batch = append(batch, ev)
			default:
				more = false
			}
		}
		for _, ev := range batch {
			sid, typ := sessionEvent(ev)
			if sid != "" && sid != f.sid {
				continue
			}
			switch typ {
			case "session_destroyed":
				gone = true
			case "session_view_changed":
				needView = true
			case "block_created", "block_closed", "block_owner_changed", "window_closed", "window_created":
				needBlocks = true
			}
		}
		if !gone && (needView || needBlocks) {
			err := f.refetch(ctx, c, needView, needBlocks)
			if errors.Is(err, ErrSessionGone) {
				gone = true
			} else if err != nil && ctx.Err() == nil {
				// A failed refetch on a live connection leaves the last
				// state; the next event fetches again.
				select {
				case <-c.Done():
					return f.dropped(c)
				default:
				}
			}
		}
		if f.opts.OnEvent != nil {
			for _, ev := range batch {
				f.opts.OnEvent(ev)
			}
		}
		if gone {
			return ErrSessionGone
		}
		if !ok {
			return f.dropped(c)
		}
	}
}

func (f *Follower) dropped(c *Conn) error {
	c.mu.Lock()
	err := c.closed
	c.mu.Unlock()
	if err == nil {
		err = errors.New("connection closed")
	}
	return fmt.Errorf("lost the connection to the server: %w", err)
}

// refetch reads the view, the blocks or both, and publishes them.
func (f *Follower) refetch(ctx context.Context, c *Conn, view, blocks bool) error {
	var v *View
	var bs []BlockInfo
	if view {
		// A repeated attach returns the view without the side effect of
		// session.view, which records the session's focus in the user's
		// focus history (LAYOUT-HISTORY-001): following a session is not
		// visiting it.
		cctx, cancel := context.WithTimeout(ctx, f.opts.Timeout)
		var att struct {
			View json.RawMessage `json:"view"`
		}
		err := c.Call(cctx, "session.attach", map[string]string{"session_id": f.sid}, &att)
		cancel()
		if err != nil {
			return gone(err)
		}
		pv, err := ParseView(att.View)
		if err != nil {
			return err
		}
		v = &pv
	}
	if blocks {
		var err error
		if bs, err = f.blocks(ctx, c); err != nil {
			return gone(err)
		}
	}
	f.publish(func(s *SessionState) {
		// A view fetched before a later one was published is stale.
		if v != nil && (s.View == nil || v.Revision >= s.View.Revision) {
			s.View = v
		}
		if blocks {
			s.Blocks = bs
		}
	})
	return nil
}

func (f *Follower) blocks(ctx context.Context, c *Conn) ([]BlockInfo, error) {
	cctx, cancel := context.WithTimeout(ctx, f.opts.Timeout)
	defer cancel()
	var out struct {
		Blocks []BlockInfo `json:"blocks"`
	}
	err := c.Call(cctx, "session.list_blocks", map[string]string{"session_id": f.sid}, &out)
	return out.Blocks, err
}

// gone turns a reply that the session does not exist into ErrSessionGone.
func gone(err error) error {
	var pe *proto.Error
	if errors.As(err, &pe) && (pe.Code == "session_not_found" || pe.Code == "not_found") {
		return fmt.Errorf("%w (%s)", ErrSessionGone, pe.Message)
	}
	return err
}

// attach attaches c to the session and reads its view and blocks.
func (f *Follower) attach(ctx context.Context, c *Conn) (SessionState, error) {
	cctx, cancel := context.WithTimeout(ctx, f.opts.Timeout)
	var att struct {
		View json.RawMessage `json:"view"`
	}
	err := c.Call(cctx, "session.attach", map[string]string{"session_id": f.sid}, &att)
	cancel()
	if err != nil {
		return SessionState{}, gone(err)
	}
	v, err := ParseView(att.View)
	if err != nil {
		return SessionState{}, err
	}
	bs, err := f.blocks(ctx, c)
	if err != nil {
		return SessionState{}, gone(err)
	}
	return SessionState{Status: Following, SessionID: f.sid, View: &v, Blocks: bs, Conn: c, Resumed: c.Welcome.Client.Resumed}, nil
}

// reconnect dials again with old's token until it can attach, the session
// turns out to be gone, or ctx ends.
func (f *Follower) reconnect(ctx context.Context, old *Conn) (*Conn, error) {
	token := old.Welcome.Client.ReconnectToken
	wait := f.opts.RetryMin
	for {
		dctx, cancel := context.WithTimeout(ctx, f.opts.Timeout)
		c, err := DialResume(dctx, old.Origin(), old.Info(), token)
		cancel()
		if err == nil {
			var st SessionState
			if st, err = f.attach(ctx, c); err == nil {
				f.publish(func(s *SessionState) {
					epoch := s.Epoch + 1
					*s = st
					s.Epoch = epoch
				})
				return c, nil
			}
			if errors.Is(err, ErrSessionGone) {
				c.Close()
				return nil, err
			}
			// Dropped rather than closed, the server holds the client for
			// the next attempt, which offers its token.
			c.drop()
			token = c.Welcome.Client.ReconnectToken
		}
		f.publish(func(s *SessionState) { s.Err = err })
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		wait = min(wait*2, f.opts.RetryMax)
	}
}

// sessionEvent returns the session and type of a session event, or "" and
// the type of a server event.
func sessionEvent(ev Event) (sid, typ string) {
	var e struct {
		Type    string `json:"type"`
		Payload struct {
			SessionID string `json:"session_id"`
			Event     struct {
				Type string `json:"type"`
			} `json:"event"`
		} `json:"payload"`
	}
	if json.Unmarshal(ev.Payload, &e) != nil {
		return "", ""
	}
	if e.Type == "session_event" {
		return e.Payload.SessionID, e.Payload.Event.Type
	}
	return e.Payload.SessionID, e.Type
}
