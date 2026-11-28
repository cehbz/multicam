package console

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

// A status its watch delivered before a Disconnect, taken once the
// Disconnect has ended the camera's connection and cleared its restart,
// leaves the restart cleared.
func TestAStatusTakenAfterItsConnectionEndedLeavesTheRestartCleared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cam, f := fed("body")
		cam.ClipLimit = 28 * time.Minute
		c := newConsole(t.Context(), []Named{cam}, saved(t, true))
		synctest.Wait()
		f.watch(t, 0) <- Status{Recording: true, Clip: 27 * time.Minute}
		synctest.Wait()
		n, cc := c.conn, c.conn.cams[0]
		n.Disconnect()
		synctest.Wait()

		ended, end := context.WithCancel(t.Context())
		end()
		n.mu.Lock()
		n.take(cc, ended, Status{Recording: true, Clip: 27*time.Minute + 59*time.Second})
		r := cc.restart
		n.mu.Unlock()
		if r.intent != noIntent || !r.seen.IsZero() {
			t.Errorf("intent %v, clip seen at %v; want no intent and no clip seen", r.intent, r.seen)
		}
	})
}

// A camera whose restart's start succeeded but which dropped before it was
// seen recording, and came back idle, takes its next turn to recording as its
// own: its intent becomes recording.
func TestATurnAfterADropIsNotTakenAsTheRestartsStart(t *testing.T) {
	now := time.Now()
	r := newRestart(clipLimit)
	r.see(Status{}, now)
	r.command(false)
	r.started = true // the restart's start was sent and succeeded
	r.firstRead()
	r.see(Status{}, now) // back, idle
	r.see(Status{Recording: true}, now)
	if r.intent != intendRecording {
		t.Errorf("intent %v, want recording after the camera's own start", r.intent)
	}
}

// A camera that drops while its restart's start is in flight, comes back
// idle and is stopped once that start succeeds, and is then seen recording
// before the stop lands, takes that sighting as the start's: its intent
// stays not recording.
func TestARecordingSightingAfterAStartInFlightAcrossADropIsTheStarts(t *testing.T) {
	now := time.Now()
	r := newRestart(clipLimit)
	r.see(Status{}, now)
	s := &restartStart{answered: make(chan struct{})}
	r.start, r.started = s, true // the restart's start is sent
	r.firstRead()
	r.see(Status{}, now) // back, idle
	r.command(false)     // the user's Stop, which waits on the start
	r.start = nil        // the start succeeds
	close(s.answered)
	r.see(Status{Recording: true}, now) // before the stop lands
	if r.intent != intendStopped {
		t.Errorf("intent %v, want not recording: the sighting is the start's", r.intent)
	}
}

// held is a camera whose start waits until release is closed, and then
// fails with the error of its context.
type held struct {
	scripted
	release chan struct{}
}

func (c *held) StartRecording(ctx context.Context) error {
	c.starts.Add(1)
	<-c.release
	return ctx.Err()
}

// A start from the page outlives its request: the request's end answers the
// page with its error, and the start, under the session, goes on.
func TestAStartFromThePageOutlivesItsRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cam := &held{scripted: *newScripted(), release: make(chan struct{})}
		c := newConsole(t.Context(), []Named{{Name: "body", Picture: Streamed{Path: "body"}, Camera: cam}}, saved(t, true))
		synctest.Wait()
		cam.watch(t, 0) <- Status{}
		synctest.Wait()

		ctx, cancel := context.WithCancel(t.Context())
		answered := make(chan report, 1)
		go func() { answered <- c.record(ctx, c.cameras, true) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if r := <-answered; r.Cameras[0].Error != context.Canceled.Error() {
			t.Errorf("answer %+v, want the request's error", r.Cameras[0])
		}
		close(cam.release)
		synctest.Wait()
		if s := c.last(c.cameras[0]); s.Error != "" {
			t.Errorf("tile %+v, want no error: the start was not ended with its request", s)
		}
		if n := cam.starts.Load(); n != 1 {
			t.Errorf("%d starts, want the page's one", n)
		}
	})
}
