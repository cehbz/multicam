package console

import (
	"context"
	"log/slog"
	"time"
)

// restartEvery is the pause between a restart's start that failed and the
// next.
const restartEvery = 15 * time.Second

// stoppedByItself is the tile's error for a camera the user wants recording
// that stopped short of its clip limit, or has none.
const stoppedByItself = "stopped by itself"

// intent is the user's intent for a camera's recording.
type intent int

const (
	noIntent intent = iota
	intendRecording
	intendStopped
)

// restart is a camera's recording intent and its restart: the clip time it
// was last seen recording with and when, whether it was last seen not
// recording, whether a restart is due, the restart's start in flight and
// whether the camera has been seen recording since, and the error its tile
// shows while connected, that it stopped by itself or the restart's last
// failure. Guarded by its connection's mu.
type restart struct {
	limit  time.Duration // the camera's clip limit; zero when it has none
	intent intent
	clip   time.Duration // the clip time last seen while recording
	seen   time.Time     // when clip was seen; zero unless last seen recording
	idle   bool          // last seen not recording since its try's first read
	due    bool
	err    string
	start  *restartStart // the restart's start in flight; nil when none
	// started: the restart's start was sent and has not failed, and the
	// camera has not been seen recording or dropped since, so its next turn
	// to recording is that start's.
	started bool
	kick    chan struct{} // wakes the camera's restarter to start it at once
}

func newRestart(limit time.Duration) restart {
	return restart{limit: limit, kick: make(chan struct{}, 1)}
}

// restartStart is a restart's start: answered is closed once the camera has
// answered it, with err.
type restartStart struct {
	answered chan struct{}
	err      error
}

// wait reports whether the start succeeded, once it is answered; ctx's error
// if ctx ends first.
func (s *restartStart) wait(ctx context.Context) (bool, error) {
	select {
	case <-s.answered:
		return s.err == nil, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// see takes st, a status of the camera's watch seen at now, and reports
// whether a restart fell due. A camera with no intent takes st's recording as
// its intent. Seen recording, its clip time is noted and a restart due ends;
// seen turning to recording, last seen not recording, by no start of its
// restart, it takes recording as its intent. Seen stopped after it was seen
// recording, while the user wants it recording: a restart is due when its
// clip time last seen plus the time since reaches its clip limit; otherwise
// it stopped by itself, and the user's intent becomes not recording. Under
// any other intent the stop agrees with it.
func (r *restart) see(st Status, now time.Time) bool {
	if r.intent == noIntent {
		r.intent = intendStopped
		if st.Recording {
			r.intent = intendRecording
		}
	}
	idle := r.idle
	r.idle = !st.Recording
	if st.Recording {
		if idle && !r.started && r.start == nil {
			r.intent = intendRecording
		}
		r.started = false
		r.clip, r.seen = st.Clip, now
		r.due, r.err = false, ""
		return false
	}
	if r.seen.IsZero() {
		return false
	}
	clip := r.clip + now.Sub(r.seen)
	r.seen = time.Time{}
	if r.intent != intendRecording {
		return false
	}
	if r.limit > 0 && clip >= r.limit {
		r.due = true
		return true
	}
	r.intent, r.err = intendStopped, stoppedByItself
	return false
}

// firstRead notes that the camera's next status is its try's first read,
// which is no turn to recording: the camera dropped, or comes up for the
// first time, so a start of its restart no longer explains its next turn,
// unless that start is still in flight.
func (r *restart) firstRead() {
	r.idle = false
	if r.start == nil {
		r.started = false
	}
}

// command takes a recording command's intent, which ends a restart due and
// clears the tile's error, and returns the restart's start in flight, nil
// when none.
func (r *restart) command(recording bool) *restartStart {
	r.intent = intendStopped
	if recording {
		r.intent = intendRecording
	}
	r.due, r.err = false, ""
	return r.start
}

// clear clears the intent and the restart, as a Disconnect does.
func (r *restart) clear() {
	r.intent, r.seen, r.idle, r.due, r.err, r.started = noIntent, time.Time{}, false, false, "", false
}

// wake wakes the camera's restarter to start it at once.
func (r *restart) wake() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// restarts starts cc while a restart is due and cc is connected and not
// recording: when woken, as the restart falls due or cc comes up with one
// due, and again restartEvery after a start that fails, until ctx, cc's
// connection, ends. A failure is shown on cc's tile until cc is seen
// recording or a recording command addresses it.
func (n *connection) restarts(ctx context.Context, cc *cameraConn) {
	r := &cc.restart
	retry := time.NewTimer(restartEvery)
	retry.Stop()
	defer retry.Stop()
	for {
		select {
		case <-r.kick:
			retry.Stop()
		case <-retry.C:
		case <-ctx.Done():
			return
		}
		n.mu.Lock()
		if !r.due || cc.phase != connected || cc.status.Recording {
			n.mu.Unlock()
			continue
		}
		s := &restartStart{answered: make(chan struct{})}
		r.start, r.started = s, true
		n.mu.Unlock()
		slog.Info("restart", "camera", cc.Name)
		s.err = cc.StartRecording(ctx)
		n.mu.Lock()
		r.start = nil
		close(s.answered)
		if s.err != nil {
			r.started = false
		}
		if s.err != nil && ctx.Err() == nil {
			slog.Error("restart", "camera", cc.Name, "err", s.err)
			if r.due {
				r.err = s.err.Error()
				retry.Reset(restartEvery)
				if cc.phase == connected {
					n.showUp(cc)
				}
			}
		}
		n.mu.Unlock()
	}
}

// command takes a recording command's intent for w, and returns the start
// in flight of w's restart, which the command waits for; nil when none.
func (n *connection) command(w *watched, recording bool) *restartStart {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, cc := range n.cams {
		if cc.watched != w {
			continue
		}
		s := cc.restart.command(recording)
		if cc.phase == connected {
			n.showUp(cc)
		}
		return s
	}
	return nil
}
