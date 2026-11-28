package console

import (
	"context"
	"log/slog"
	"time"
)

// restartEvery is the pause between a restart's start that failed and the
// next.
const restartEvery = 15 * time.Second

// tryFirst is the pause after a failed try of a camera whose intent is
// recording, while the server is Connected; each later failure doubles it,
// up to tryMost.
const (
	tryFirst = 15 * time.Second
	tryMost  = 2 * time.Minute
)

// startsWhenConnected is the error of a start to a camera not connected,
// while Connected, on its answer and on its tile until it comes up;
// notConnected is the error of any other recording command to a camera not
// connected.
const (
	startsWhenConnected = "starts when connected"
	notConnected        = "not connected"
)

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
// recording, the restart's start in flight and whether the camera has been
// seen recording since, the error its tile shows while connected, that it
// stopped by itself or the restart's last failure, and whether a start
// addressed it while it was down. Guarded by its connection's mu.
type restart struct {
	limit  time.Duration // the camera's clip limit; zero when it has none
	intent intent
	clip   time.Duration // the clip time last seen while recording
	seen   time.Time     // when clip was seen; zero unless last seen recording
	idle   bool          // last seen not recording since its try's first read
	err    string
	start  *restartStart // the restart's start in flight; nil when none
	// started: the restart's start was sent and has not failed, and the
	// camera has not been seen recording or dropped since, so its next turn
	// to recording is that start's.
	started bool
	// whenUp: a start addressed the camera while it was down, so its tile
	// says it starts when connected until it comes up.
	whenUp bool
	kick   chan struct{} // wakes the camera's restarter to start it at once
	retry  *time.Timer   // the restarter's pause after a failed start; nil while none runs
}

func newRestart(limit time.Duration) restart {
	return restart{limit: limit, kick: make(chan struct{}, 1)}
}

// restartStart is a start of the camera from its intent, the restarter's or
// one from the page: answered is closed once the camera has answered it,
// with err.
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
// whether it stopped at its clip limit. A camera with no intent takes st's
// recording as its intent. Seen recording, its clip time is noted and the
// tile's error cleared; seen turning to recording, last seen not recording,
// by no start of its restart, it takes recording as its intent. Seen stopped
// after it was seen recording, while the user wants it recording: it stopped
// at its limit when its clip time last seen plus the time since reaches its
// clip limit; otherwise it stopped by itself, and the user's intent becomes
// not recording. Under any other intent the stop agrees with it.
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
		r.err = ""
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
	r.idle, r.whenUp = false, false
	if r.start == nil {
		r.started = false
	}
}

// wantsStart reports whether the camera, recording or not, is to be started
// from its intent: its intent is recording, it is not recording, and no
// start of its restart is in flight or waits to be seen recording.
func (r *restart) wantsStart(recording bool) bool {
	return r.intent == intendRecording && !recording && r.start == nil && !r.started
}

// command takes a recording command's intent, which clears the tile's
// error, and for a stop its note that it starts when connected; it returns
// the restart's start in flight, nil when none.
func (r *restart) command(recording bool) *restartStart {
	r.intent = intendStopped
	if recording {
		r.intent = intendRecording
	} else {
		r.whenUp = false
	}
	r.err = ""
	return r.start
}

// begin makes a new start of the camera from its intent the one in flight,
// its next sighting recording that start's, and returns it.
func (r *restart) begin() *restartStart {
	s := &restartStart{answered: make(chan struct{})}
	r.start, r.started = s, true
	return s
}

// clear clears the intent and the restart, as a Disconnect does.
func (r *restart) clear() {
	r.intent, r.seen, r.idle, r.err, r.started, r.whenUp = noIntent, time.Time{}, false, "", false, false
}

// wake wakes the camera's restarter to start it at once.
func (r *restart) wake() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// restarts starts cc while its intent is recording and it is connected and
// not recording, with no start from its intent in flight or waiting to be
// seen: when woken, as it comes up or stops at its clip limit, and again
// restartEvery after a start from its intent that fails, its own or one
// from the page, until ctx, the session, ends. It runs once per session,
// and closes done when it returns.
func (n *connection) restarts(ctx context.Context, cc *cameraConn, done chan struct{}) {
	r := &cc.restart
	retry := time.NewTimer(restartEvery)
	retry.Stop()
	n.mu.Lock()
	r.retry = retry
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		retry.Stop()
		r.retry = nil
		if cc.restarted == done {
			cc.restarted = nil
		}
		n.mu.Unlock()
		close(done)
	}()
	for {
		select {
		case <-r.kick:
		case <-retry.C:
		case <-ctx.Done():
			return
		}
		n.mu.Lock()
		if cc.phase != connected || !r.wantsStart(cc.status.Recording) {
			n.mu.Unlock()
			continue
		}
		s := r.begin()
		n.mu.Unlock()
		slog.Info("restart", "camera", cc.Name)
		err := cc.StartRecording(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("restart", "camera", cc.Name, "err", err)
		}
		n.mu.Lock()
		n.answer(cc, s, err)
		n.mu.Unlock()
	}
}

// answer ends s, cc's start from its intent in flight, with err, the
// camera's answer. Succeeded, it ends the restarter's pause after a failed
// start; failed while cc's intent is recording, the failure shows on cc's
// tile until cc is seen recording or a recording command addresses it, and
// the restarter tries again restartEvery later. Called with n.mu held.
func (n *connection) answer(cc *cameraConn, s *restartStart, err error) {
	r := &cc.restart
	r.start, s.err = nil, err
	close(s.answered)
	if err == nil {
		if r.retry != nil {
			r.retry.Stop()
		}
		return
	}
	r.started = false
	if r.intent != intendRecording || r.retry == nil {
		return
	}
	r.err = err.Error()
	r.retry.Reset(restartEvery)
	if cc.phase == connected {
		n.showUp(cc)
	}
}

// send sends s, cc's start from its intent that a recording command made,
// under the session, and answers it. Called with n.mu held.
func (n *connection) send(cc *cameraConn, s *restartStart) {
	session, sent := n.session, make(chan struct{})
	cc.sending = sent
	go func() {
		defer close(sent)
		err := cc.StartRecording(session)
		n.mu.Lock()
		defer n.mu.Unlock()
		n.answer(cc, s, err)
		if cc.sending == sent {
			cc.sending = nil
		}
	}()
}

// command takes a recording command's intent for w and returns the start
// from its intent in flight, which the command waits for, nil when none; or,
// for a start to w connected and not recording with none in flight, the
// command's own start, sent under the session and in flight until it is
// answered, and mine set; and the error w answers with when the command
// isn't sent to it. While Disconnected
// no intent is set and no camera is connected. Connected, a camera not
// connected is not commanded: a stop ends its try's pause; a start gives it
// a try when it has none running and none pending, and it starts when
// connected.
func (n *connection) command(w *watched, recording bool) (s *restartStart, mine bool, refusal string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, cc := range n.cams {
		if cc.watched != w {
			continue
		}
		if !n.connected {
			return nil, false, notConnected
		}
		s := cc.restart.command(recording)
		if cc.phase == connected {
			if recording && s == nil && !cc.status.Recording {
				s, mine = cc.restart.begin(), true
				n.send(cc, s)
			}
			n.showUp(cc)
			return s, mine, ""
		}
		if !recording {
			if cc.paused {
				cc.wakeKeep()
			}
			n.set(cc, cc.shown)
			return s, false, notConnected
		}
		cc.restart.whenUp = true
		if cc.running {
			n.set(cc, cc.shown)
		} else {
			n.startKeep(cc)
		}
		return s, false, startsWhenConnected
	}
	return nil, false, notConnected
}
