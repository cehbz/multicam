package console

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Link is a camera's own network path: brought up before the camera is
// reached and taken down after.
type Link interface {
	// Join brings the link up, adopting it if it is up already: one try.
	Join(ctx context.Context) (Joined, error)
	// Leave takes the link down, whatever its state.
	Leave(ctx context.Context) error
}

// Joined is a link that is up, watched for its loss.
type Joined interface {
	// Lost is closed once the link is lost; Err says why.
	Lost() <-chan struct{}
	Err() error
	// Close ends the watch, leaving the link up.
	Close() error
}

// StateFile is the file that keeps the server's connection state across
// restarts: the user's last Connect or Disconnect. With no file the server is
// Disconnected.
type StateFile string

const (
	savedConnected    = "connected"
	savedDisconnected = "disconnected"
)

// Connected reads whether the saved state is Connected.
func (f StateFile) Connected() (bool, error) {
	b, err := os.ReadFile(string(f))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch s := strings.TrimSpace(string(b)); s {
	case savedConnected:
		return true, nil
	case savedDisconnected:
		return false, nil
	default:
		return false, errors.New(string(f) + ": " + s + " is not connected or disconnected")
	}
}

// Save replaces the saved state.
func (f StateFile) Save(connected bool) error {
	s := savedDisconnected
	if connected {
		s = savedConnected
	}
	tmp, err := os.CreateTemp(filepath.Dir(string(f)), filepath.Base(string(f))+".*")
	if err != nil {
		return err
	}
	_, err = tmp.WriteString(s + "\n")
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), string(f))
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// connectReport is Connect's answer: the server's state afterwards, why no
// camera is up or why the Connect ended, and every camera's state.
type connectReport struct {
	Connection connState `json:"connection"`
	Error      string    `json:"error,omitempty"`
	Cameras    []state   `json:"cameras"`
}

// disconnectReport is Disconnect's answer: the cameras whose last known
// state was recording, which go on recording.
type disconnectReport struct {
	Connection connState `json:"connection"`
	Recording  []string  `json:"recording"`
}

// leaveTimeout bounds each link's Leave.
const leaveTimeout = 10 * time.Second

// connection is the server's connection to its cameras: Connected or
// Disconnected, as the user last asked and the state file keeps. While
// Connected each camera gets one try to come up (once its precondition, if it
// has one, holds: its link joined, if it has one, then watched), and one more
// each time it drops. A camera whose intent is recording is tried again after
// each failed try, on a backoff from tryFirst to tryMost, and started once it
// is up; any other camera that does not come up stays down until the next
// Connect or a start addressed to it. Disconnected, nothing is tried.
type connection struct {
	board *console // where the cameras' states and the server's are shown
	saved StateFile
	base  context.Context // the server's lifetime
	cams  []*cameraConn
	// joins has one slot: links are joined one at a time, since joins at
	// once collide on the radio.
	joins chan struct{}

	mu         sync.Mutex
	connected  bool
	session    context.Context // the cameras' connections run under it while Connected
	end        context.CancelFunc
	attempts   map[*attempt]struct{} // the running Connects; a Disconnect ends them all
	attemptSeq uint64                // the last attempt's id
	leaving    chan struct{}         // closed once the running Disconnect has left the links
}

// cameraConn is one camera's connection.
type cameraConn struct {
	*watched
	phase   connState
	shown   state         // its state as last set, without its note that it starts when connected
	running bool          // its keep runs
	done    chan struct{} // closed when its keep returns
	// paused: its keep is in the pause after a failed try, with no try
	// running; woken on wake, by a Connect that gives it a try or a stop that
	// ends the pause.
	paused  bool
	wake    chan struct{}
	settled chan struct{} // closed when its try ends or waits; nil when not trying
	status  Status        // its watch's last, while connected
	feed    *feed         // its relayed picture's feed this connection; nil until started
	restart restart       // the user's intent for its recording, and its restart
	// restarted is closed when its restarter for the session returns; nil
	// when none runs.
	restarted chan struct{}
	// sending is closed when the start a recording command sent under the
	// session is answered; nil when none is in flight.
	sending chan struct{}
}

// attempt is a running Connect.
type attempt struct{ id uint64 } // id: a zero-size value could share one address

func newConnection(base context.Context, board *console, saved StateFile) *connection {
	n := &connection{board: board, saved: saved, base: base, joins: make(chan struct{}, 1), attempts: map[*attempt]struct{}{}}
	for _, w := range board.cameras {
		n.cams = append(n.cams, &cameraConn{watched: w, phase: disconnected, wake: make(chan struct{}, 1), restart: newRestart(w.ClipLimit)})
	}
	return n
}

// restore brings the server to its saved state: Connect when it is
// Connected, otherwise Disconnect, which leaves any link found up.
func (n *connection) restore() {
	connected, err := n.saved.Connected()
	if err != nil {
		slog.Error("connection state", "err", err)
	}
	if connected {
		n.Connect(n.base)
	} else {
		n.Disconnect()
	}
}

// Connect saves Connected and gives each camera down with no try running a
// try, a camera in its keep's pause included, and reports once each try it
// started has ended or waits, for its precondition or its camera's first
// read: at once, with no error, when it started none. When it started a try
// and no camera is up the report says so, and the server stays Connected.
// Each Connect does this, whether another runs or not; a Disconnect ends
// every running Connect. The Connect runs on when ctx ends, without
// reporting.
func (n *connection) Connect(ctx context.Context) connectReport {
	n.mu.Lock()
	n.attemptSeq++
	a := &attempt{id: n.attemptSeq}
	n.attempts[a] = struct{}{}
	n.show()
	n.mu.Unlock()
	done := make(chan connectReport, 1)
	go func() { done <- n.connect(a) }()
	select {
	case r := <-done:
		return r
	case <-ctx.Done():
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.report(ctx.Err().Error())
	}
}

// running reports whether a is a Connect no Disconnect has ended; called
// with n.mu held.
func (n *connection) running(a *attempt) bool {
	_, ok := n.attempts[a]
	return ok
}

func (n *connection) connect(a *attempt) connectReport {
	n.mu.Lock()
	for n.leaving != nil && n.running(a) {
		leaving := n.leaving
		n.mu.Unlock()
		<-leaving
		n.mu.Lock()
	}
	if !n.running(a) {
		return n.ended()
	}
	if err := n.saved.Save(true); err != nil {
		slog.Error("connection state", "err", err)
	}
	n.connected = true
	if n.session == nil {
		n.session, n.end = context.WithCancel(n.base)
		for _, cc := range n.cams {
			cc.restarted = make(chan struct{})
			go n.restarts(n.session, cc, cc.restarted)
		}
	}
	var tries []chan struct{}
	for _, cc := range n.cams {
		switch {
		case !cc.running:
			n.startKeep(cc)
		case cc.paused:
			cc.paused = false
			n.set(cc, state{Connection: connecting})
			cc.wakeKeep()
		default:
			continue
		}
		tries = append(tries, cc.settled)
	}
	n.show()
	n.mu.Unlock()
	for _, t := range tries {
		<-t
	}

	n.mu.Lock()
	if !n.running(a) {
		return n.ended()
	}
	defer n.mu.Unlock()
	delete(n.attempts, a)
	n.show()
	if len(tries) > 0 && !slices.ContainsFunc(n.cams, func(cc *cameraConn) bool { return cc.phase == connected }) {
		return n.report("no camera answered")
	}
	return n.report("")
}

// ended is the report of a Connect a Disconnect ended, once the Disconnect
// has left the links. Called with n.mu held, which it releases.
func (n *connection) ended() connectReport {
	if leaving := n.leaving; leaving != nil {
		n.mu.Unlock()
		<-leaving
		n.mu.Lock()
	}
	defer n.mu.Unlock()
	return n.report("ended by Disconnect")
}

// report is Connect's report as things stand; called with n.mu held.
func (n *connection) report(err string) connectReport {
	r := connectReport{Connection: disconnected, Error: err}
	if n.connected {
		r.Connection = connected
	}
	for _, cc := range n.cams {
		r.Cameras = append(r.Cameras, n.board.last(cc.watched))
	}
	return r
}

// Disconnect saves Disconnected, then ends every running Connect and every
// camera's connection and leaves the links. Every camera is shown off, with
// no error. The cameras go on recording; it reports those whose last known
// state is recording.
func (n *connection) Disconnect() disconnectReport {
	n.mu.Lock()
	recording, leave := n.disconnect()
	for _, cc := range n.cams {
		if !cc.running {
			n.set(cc, state{Connection: disconnected})
		}
	}
	n.mu.Unlock()
	leave()
	return disconnectReport{Connection: disconnected, Recording: recording}
}

// disconnect saves Disconnected and ends the session, and returns the
// cameras last known recording and the call, made without n.mu, that waits
// for the cameras' connections to end and leaves the links. Called with n.mu
// held.
func (n *connection) disconnect() ([]string, func()) {
	if err := n.saved.Save(false); err != nil {
		slog.Error("connection state", "err", err)
	}
	n.connected = false
	if n.end != nil {
		n.end()
		n.session, n.end = nil, nil
	}
	clear(n.attempts)
	before, leaving := n.leaving, make(chan struct{})
	n.leaving = leaving
	recording := []string{}
	var running []chan struct{}
	for _, cc := range n.cams {
		cc.restart.clear()
		if n.board.last(cc.watched).recording() {
			recording = append(recording, cc.Name)
		}
		if cc.running {
			running = append(running, cc.done)
		}
		if cc.restarted != nil {
			running = append(running, cc.restarted)
		}
		if cc.sending != nil {
			running = append(running, cc.sending)
		}
	}
	n.show()
	return recording, func() {
		if before != nil {
			<-before
		}
		for _, done := range running {
			<-done
		}
		for _, cc := range n.cams {
			if cc.Link == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(n.base), leaveTimeout)
			if err := cc.Link.Leave(ctx); err != nil {
				slog.Error("leave", "camera", cc.Name, "err", err)
			}
			cancel()
		}
		n.mu.Lock()
		if n.leaving == leaving {
			n.leaving = nil
		}
		n.mu.Unlock()
		close(leaving)
	}
}

// startKeep gives cc, down with no keep running, a try: its keep, run for
// the session. Called with n.mu held.
func (n *connection) startKeep(cc *cameraConn) {
	cc.running, cc.done = true, make(chan struct{})
	n.set(cc, state{Connection: connecting})
	go n.keep(n.session, cc)
}

// wakeKeep wakes cc's keep from its pause. Called with n.mu held.
func (cc *cameraConn) wakeKeep() {
	select {
	case cc.wake <- struct{}{}:
	default:
	}
}

// keep runs one camera's connection for session: a try, then its states
// until it drops, then one more try, and so on until the session ends or a
// try fails. After a failed try, while the camera's intent is recording, it
// pauses, the camera shown down with the try's error, and tries again: the
// pause is tryFirst after the first failure and doubles after each later
// one, up to tryMost. A Connect during the pause gives the camera its try at
// once, and the pause after that try fails is tryFirst again; a stop
// addressed to the camera, its intent no longer recording, ends the pause
// and the keep.
func (n *connection) keep(session context.Context, cc *cameraConn) {
	var pause time.Duration // the last pause since the camera was last up; zero when none
	for {
		u, err := n.try(session, cc)
		if err == nil {
			pause = 0
			err = n.follow(session, cc, u)
			if session.Err() == nil {
				slog.Warn("camera dropped", "camera", cc.Name, "err", err)
				n.mu.Lock()
				n.set(cc, state{Connection: connecting})
				n.mu.Unlock()
				continue
			}
		}
		if session.Err() != nil {
			err = nil
		} else {
			slog.Error("connect", "camera", cc.Name, "err", err)
		}
		n.mu.Lock()
		if err == nil || cc.restart.intent != intendRecording {
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			n.ends(cc, msg)
			return
		}
		pause = min(max(2*pause, tryFirst), tryMost)
		n.set(cc, state{Connection: disconnected, Error: err.Error()})
		cc.paused = true
		select {
		case <-cc.wake: // a wake from before this pause
		default:
		}
		n.mu.Unlock()
		switch n.pause(session, cc, pause) {
		case pauseEnded:
			return
		case pauseConnect:
			pause = 0
		}
	}
}

// pauseEnd is how a keep's pause ends.
type pauseEnd int

const (
	pauseOver    pauseEnd = iota // its time is up: the keep tries
	pauseConnect                 // a Connect gave the camera its try
	pauseEnded                   // the keep ended
)

// pause waits d, or until cc's keep is woken or session ends, and reports
// how it ended. Over, or ended by a Connect's try, the keep goes on to a try,
// cc shown trying. Ended by a stop, cc's intent no longer recording, the keep
// ends with cc shown down with its error; ended by the session's end, cc is
// shown disconnected.
func (n *connection) pause(session context.Context, cc *cameraConn, d time.Duration) pauseEnd {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-cc.wake:
	case <-session.Done():
	}
	n.mu.Lock()
	switch {
	case session.Err() != nil:
		n.ends(cc, "")
		return pauseEnded
	case !cc.paused:
		n.mu.Unlock()
		return pauseConnect
	case cc.restart.intent != intendRecording:
		n.ends(cc, cc.shown.Error)
		return pauseEnded
	}
	cc.paused = false
	n.set(cc, state{Connection: connecting})
	n.mu.Unlock()
	return pauseOver
}

// ends ends cc's keep, cc shown down with the error err, empty for none.
// Called with n.mu held, which it releases.
func (n *connection) ends(cc *cameraConn, err string) {
	defer n.mu.Unlock()
	n.set(cc, state{Connection: disconnected, Error: err})
	cc.paused, cc.running = false, false
	close(cc.done)
}

// upCamera is a camera that is up: its link, if it has one, and its watch.
type upCamera struct {
	joined Joined             // nil without a link
	states <-chan Status      // the watch's
	live   context.Context    // ends with the camera's connection
	end    context.CancelFunc // ends the watch and live
}

// down ends u's watch, waiting for its channel to close, and closes its
// link's watch, leaving the link up.
func (u *upCamera) down() {
	u.end()
	for range u.states {
	}
	if u.joined != nil {
		u.joined.Close()
	}
}

// errWatchEnded is the drop of a camera whose watch ended.
var errWatchEnded = errors.New("watch ended")

// readAgain is the pause between a camera's failed first read and the next,
// while its link holds.
const readAgain = 5 * time.Second

// try brings cc up once, once its precondition holds: its link joined, one
// join at a time, then its watch started and its first status read. A camera
// on a link is read again after a failed first read, without limit, while
// the link holds, cc shown waiting for the camera meanwhile; one without a
// link gets one read.
func (n *connection) try(session context.Context, cc *cameraConn) (*upCamera, error) {
	if p := cc.Precondition; p != nil {
		if err := n.await(session, cc, p); err != nil {
			return nil, err
		}
	}
	if cc.Link == nil {
		return n.read(session, cc, nil)
	}
	joined, err := n.join(session, cc.Link)
	if err != nil {
		return nil, err
	}
	var last string // the last failed read's error, logged once in a row
	for {
		u, err := n.read(session, cc, joined)
		if err == nil {
			return u, nil
		}
		select {
		case <-joined.Lost():
			err = joined.Err()
		case <-session.Done():
			err = session.Err()
		default:
			if err.Error() != last {
				slog.Warn("first read", "camera", cc.Name, "err", err)
				last = err.Error()
			}
			n.mu.Lock()
			n.set(cc, state{Connection: connecting, Waiting: "the camera"})
			n.mu.Unlock()
			select {
			case <-time.After(readAgain):
				continue
			case <-joined.Lost():
				err = joined.Err()
			case <-session.Done():
				err = session.Err()
			}
		}
		joined.Close()
		return nil, err
	}
}

// join joins link, one join at a time.
func (n *connection) join(session context.Context, link Link) (Joined, error) {
	select {
	case n.joins <- struct{}{}:
	case <-session.Done():
		return nil, session.Err()
	}
	defer func() { <-n.joins }()
	return link.Join(session)
}

// read starts cc's watch and reads its first status, which shows cc up. On
// joined, cc's link (nil without one), the read ends when the link is lost,
// the watch's start included, with the link's error; a read that fails
// leaves the link's watch open.
func (n *connection) read(session context.Context, cc *cameraConn, joined Joined) (*upCamera, error) {
	live, end := context.WithCancel(session)
	var lost <-chan struct{}
	if joined != nil {
		lost = joined.Lost()
	}
	// A watch's start may make the first read itself: the link's loss ends
	// it, and once it has returned the select below watches the loss.
	started, cut := make(chan struct{}), make(chan bool, 1)
	go func() {
		select {
		case <-lost:
			end()
			cut <- true
		case <-started:
			cut <- false
		}
	}()
	states, err := cc.Watch(live)
	close(started)
	if <-cut {
		err = joined.Err()
		if states != nil {
			for range states {
			}
		}
	}
	if err != nil {
		end()
		return nil, err
	}
	u := &upCamera{joined: joined, states: states, live: live, end: end}
	select {
	case st, ok := <-states:
		if ok {
			n.mu.Lock()
			n.take(cc, u.live, st)
			n.mu.Unlock()
			return u, nil
		}
		err = errWatchEnded
	case <-lost:
		err = joined.Err()
	case <-session.Done():
		err = session.Err()
	}
	end()
	for range states {
	}
	return nil, err
}

// await waits for p, cc's precondition, cc shown waiting for it meanwhile.
func (n *connection) await(session context.Context, cc *cameraConn, p Precondition) error {
	n.mu.Lock()
	n.set(cc, state{Connection: connecting, Waiting: p.String()})
	n.mu.Unlock()
	if err := p.Wait(session); err != nil {
		return err
	}
	n.mu.Lock()
	n.set(cc, state{Connection: connecting})
	n.mu.Unlock()
	return nil
}

// follow shows u's statuses until it drops, its link lost or its watch ended,
// or the session ends, and returns why, with u down and its feed ended.
func (n *connection) follow(session context.Context, cc *cameraConn, u *upCamera) error {
	lostLink := false
	defer func() {
		n.mu.Lock()
		f := cc.feed
		cc.feed = nil
		n.mu.Unlock()
		if f != nil && lostLink {
			f.abandon()
		}
		u.down()
		if f != nil {
			<-f.ended
		}
	}()
	var lost <-chan struct{}
	if u.joined != nil {
		lost = u.joined.Lost()
	}
	for {
		select {
		case st, ok := <-u.states:
			if !ok {
				return errWatchEnded
			}
			n.mu.Lock()
			n.take(cc, u.live, st)
			n.mu.Unlock()
		case <-lost:
			lostLink = true
			return u.joined.Err()
		case <-session.Done():
			return session.Err()
		}
	}
}

// take shows st, a status of cc's watch, notes it for cc's restart and
// starts the feed of a relayed picture for live, cc's connection, the first
// time st says its liveview can start. cc stopping at its clip limit, or
// coming up to be started from its intent, wakes its restarter. A status
// taken once live has ended, as after a Disconnect that cleared cc's
// restart, is dropped. Called with n.mu held.
func (n *connection) take(cc *cameraConn, live context.Context, st Status) {
	if live.Err() != nil {
		return
	}
	up := cc.phase == connected
	if !up {
		cc.restart.firstRead()
	}
	atLimit := cc.restart.see(st, time.Now())
	cc.status = st
	if r, ok := cc.Picture.(Relayed); ok && st.Picture && cc.feed == nil {
		f := newFeed()
		cc.feed = f
		go f.run(live, cc.Name, r.Source, func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			if cc.feed == f {
				n.showUp(cc)
			}
		})
	}
	n.showUp(cc)
	if atLimit || !up && cc.restart.wantsStart(st.Recording) {
		cc.restart.wake()
	}
}

// showUp shows cc connected with its watch's last status, a relayed picture
// playable while its feed delivers frames, and its restart's error. Called
// with n.mu held.
func (n *connection) showUp(cc *cameraConn) {
	st := cc.status
	if _, ok := cc.Picture.(Relayed); ok {
		st.Picture = cc.feed != nil && cc.feed.delivering()
	}
	n.set(cc, state{Connection: connected, Recording: &st.Recording, Picture: st.Picture, Error: cc.restart.err})
}

// set makes s cc's state, settling its try when s is not connecting or
// waits. Not connected with no error of its own, cc says it starts when
// connected while a start addressed it while down. Called with n.mu held.
func (n *connection) set(cc *cameraConn, s state) {
	s.Name = cc.Name
	cc.phase, cc.shown = s.Connection, s
	if s.Connection != connected && s.Error == "" && cc.restart.whenUp {
		s.Error = startsWhenConnected
	}
	trying := s.Connection == connecting && s.Waiting == ""
	switch {
	case trying && cc.settled == nil:
		cc.settled = make(chan struct{})
	case !trying && cc.settled != nil:
		close(cc.settled)
		cc.settled = nil
	}
	n.board.set(cc.watched, s)
}

// show shows the server's state; called with n.mu held.
func (n *connection) show() {
	s := serverState{Connection: disconnected, Connecting: len(n.attempts) > 0}
	if n.connected {
		s.Connection = connected
	}
	n.board.setServer(s)
}

// frames is a viewer's frames of w's feed, as the feed's frames gives them
// for ctx; nil when the feed isn't running.
func (n *connection) frames(w *watched, ctx context.Context) func() ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, cc := range n.cams {
		if cc.watched == w && cc.feed != nil {
			return cc.feed.frames(ctx)
		}
	}
	return nil
}

// wait returns once base has ended and every camera's connection, restarter
// and start a command sent with it.
func (n *connection) wait() {
	<-n.base.Done()
	for {
		n.mu.Lock()
		var running []chan struct{}
		for _, cc := range n.cams {
			if cc.running {
				running = append(running, cc.done)
			}
			if cc.restarted != nil {
				running = append(running, cc.restarted)
			}
			if cc.sending != nil {
				running = append(running, cc.sending)
			}
		}
		n.mu.Unlock()
		if len(running) == 0 {
			return
		}
		for _, done := range running {
			<-done
		}
	}
}
