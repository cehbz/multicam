package console

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

// clipLimit is the test body's clip limit.
const clipLimit = 28 * time.Minute

// limited returns the console for one body with a clip limit, saved
// Connected, its first watch's channel and the console's events, the body
// up and idle. Called in the test's bubble.
func limited(t *testing.T, limit time.Duration) (http.Handler, *scripted, chan Status, <-chan string) {
	t.Helper()
	cam, f := fed("body")
	cam.ClipLimit = limit
	console := New(t.Context(), []Named{cam}, saved(t, true))
	events := stream(t, console)
	synctest.Wait()
	ch := f.watch(t, 0)
	ch <- Status{Clip: -1}
	synctest.Wait()
	for len(events) > 0 {
		<-events
	}
	return console, f, ch, events
}

// send delivers st on the watch's channel and lets the console take it.
func send(ch chan Status, st Status) {
	ch <- st
	synctest.Wait()
}

// recordTo starts the body from the console and runs its clip to length,
// the body reporting its clip time each minute and at length.
func recordTo(t *testing.T, console http.Handler, ch chan Status, length time.Duration) {
	t.Helper()
	<-post(console, "/body/start")
	runClip(ch, length)
}

// runClip runs the body's clip from its start to length, the body reporting
// its clip time at the start, each minute and at length.
func runClip(ch chan Status, length time.Duration) {
	send(ch, Status{Recording: true, Clip: 0})
	for clip := time.Minute; clip < length; clip += time.Minute {
		time.Sleep(time.Minute)
		send(ch, Status{Recording: true, Clip: clip})
	}
	time.Sleep(length - length.Truncate(time.Minute))
	send(ch, Status{Recording: true, Clip: length})
}

func TestACameraStoppedAtItsClipLimitIsStartedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		recordTo(t, console, ch, 27*time.Minute+59*time.Second)
		time.Sleep(2 * time.Second)
		send(ch, Status{Clip: -1})
		if n := f.starts.Load(); n != 2 {
			t.Fatalf("%d starts, want the console's and the restart", n)
		}
		send(ch, Status{Recording: true, Clip: 0})
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 2 {
			t.Errorf("%d starts, want none once the body records again", n)
		}
	})
}

func TestACameraThatStopsShortOfItsClipLimitStoppedByItself(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, events := limited(t, clipLimit)
		recordTo(t, console, ch, 10*time.Minute)
		send(ch, Status{Clip: -1})
		assertLatest(t, events, `{"name":"body","connection":"connected","recording":false,"error":"stopped by itself"}`)
		close(ch) // a drop: its intent is no longer recording, so its next try starts nothing
		send(f.watch(t, time.Minute), Status{Clip: -1})
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want only the console's", n)
		}
	})
}

func TestACameraWithoutAClipLimitIsNeverStartedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, events := limited(t, 0)
		recordTo(t, console, ch, 40*time.Minute)
		send(ch, Status{Clip: -1})
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want only the console's", n)
		}
		assertLatest(t, events, `{"name":"body","connection":"connected","recording":false,"error":"stopped by itself"}`)
	})
}

func TestAStopFromTheConsoleIsNotFollowedByAStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, events := limited(t, clipLimit)
		recordTo(t, console, ch, 28*time.Minute+30*time.Second)
		answer := post(console, "/body/stop")
		synctest.Wait()
		send(ch, Status{Clip: -1})
		<-answer
		time.Sleep(time.Minute)
		synctest.Wait()
		if starts, stops := f.starts.Load(), f.stops.Load(); starts != 1 || stops != 1 {
			t.Errorf("%d starts, %d stops; want the console's one of each", starts, stops)
		}
		assertLatest(t, events, `{"name":"body","connection":"connected","recording":false}`)
	})
}

func TestARestartThatFailsIsTriedAgainEvery15s(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, events := limited(t, clipLimit)
		recordTo(t, console, ch, 28*time.Minute+5*time.Second)
		refused := errors.New("startMovieRec: camera error 1 (Any)")
		f.startFail.Store(&refused)
		send(ch, Status{Clip: -1})
		if n := f.starts.Load(); n != 2 {
			t.Fatalf("%d starts, want the console's and the restart's", n)
		}
		assertLatest(t, events, `{"name":"body","connection":"connected","recording":false,"error":"startMovieRec: camera error 1 (Any)"}`)
		time.Sleep(14 * time.Second)
		synctest.Wait()
		if n := f.starts.Load(); n != 2 {
			t.Errorf("%d starts 14 s after the refusal, want no new one yet", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if n := f.starts.Load(); n != 3 {
			t.Errorf("%d starts 16 s after the refusal, want it tried again", n)
		}
		f.startFail.Store(nil)
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if n := f.starts.Load(); n != 4 {
			t.Errorf("%d starts, want the restart tried again", n)
		}
		send(ch, Status{Recording: true, Clip: 0})
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 4 {
			t.Errorf("%d starts, want none once the body records", n)
		}
	})
}

func TestAStartFromThePageThatIsRefusedIsTriedAgainEvery15s(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		refused := errors.New("startMovieRec: camera error 1 (Any)")
		f.startFail.Store(&refused)
		<-post(console, "/body/start")
		if n := f.starts.Load(); n != 1 {
			t.Fatalf("%d starts, want the console's", n)
		}
		time.Sleep(14 * time.Second)
		synctest.Wait()
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts 14 s after the refusal, want no new one yet", n)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if n := f.starts.Load(); n != 2 {
			t.Errorf("%d starts 16 s after the refusal, want it tried again", n)
		}
		f.startFail.Store(nil)
		time.Sleep(15 * time.Second)
		synctest.Wait()
		if n := f.starts.Load(); n != 3 {
			t.Errorf("%d starts, want it tried again", n)
		}
		send(ch, Status{Recording: true, Clip: 0})
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 3 {
			t.Errorf("%d starts, want none once the body records", n)
		}
	})
}

func TestARestartDueHoldsAcrossADrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		recordTo(t, console, ch, 28*time.Minute+5*time.Second)
		lost := errors.New("startMovieRec: context deadline exceeded")
		f.startFail.Store(&lost)
		send(ch, Status{Clip: -1})
		close(ch) // the stall that failed the start ends the watch
		next := f.watch(t, time.Minute)
		f.startFail.Store(nil)
		send(next, Status{Clip: -1})
		if n := f.starts.Load(); n != 3 {
			t.Errorf("%d starts, want the restart sent again once the body is back", n)
		}
	})
}

func TestAStopAtTheLimitFoundByATrysFirstReadIsStartedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		recordTo(t, console, ch, 27*time.Minute+50*time.Second)
		close(ch) // a drop before the clip's end
		next := f.watch(t, time.Minute)
		time.Sleep(20 * time.Second)
		send(next, Status{Clip: -1})
		if n := f.starts.Load(); n != 2 {
			t.Errorf("%d starts, want the stop found at 28:10 restarted", n)
		}
	})
}

func TestAStopAtTheLimitAfterAStallIsStartedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		recordTo(t, console, ch, 26*time.Minute)
		time.Sleep(3 * time.Minute) // the watch hears nothing, then the stop
		send(ch, Status{Clip: -1})
		if n := f.starts.Load(); n != 2 {
			t.Errorf("%d starts, want the stop at 29:00 restarted", n)
		}
	})
}

func TestACameraWithNoIntentTakesItsFirstRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cam, f := fed("body")
		cam.ClipLimit = clipLimit
		New(t.Context(), []Named{cam}, saved(t, true))
		synctest.Wait()
		ch := f.watch(t, 0)
		send(ch, Status{Recording: true, Clip: 27*time.Minute + 59*time.Second})
		time.Sleep(2 * time.Second)
		send(ch, Status{Clip: -1})
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want the clip found recording restarted at its limit", n)
		}
	})
}

func TestDisconnectClearsTheIntent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, events := limited(t, clipLimit)
		recordTo(t, console, ch, 27*time.Minute+59*time.Second)
		disconnect(t, console)
		time.Sleep(time.Minute)
		answer := post(console, "/connect")
		synctest.Wait()
		send(f.watch(t, 0), Status{Clip: -1})
		connectAnswer(t, answer)
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want none after the Disconnect", n)
		}
		assertLatest(t, events,
			`connection {"connection":"connected","connecting":false}`,
			`{"name":"body","connection":"connected","recording":false}`)
	})
}

func TestARecordingCommandEndsARestartDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		recordTo(t, console, ch, 28*time.Minute+5*time.Second)
		refused := errors.New("startMovieRec: camera error 1 (Any)")
		f.startFail.Store(&refused)
		send(ch, Status{Clip: -1})
		<-post(console, "/body/stop")
		time.Sleep(time.Minute)
		synctest.Wait()
		if starts, stops := f.starts.Load(), f.stops.Load(); starts != 2 || stops != 0 {
			t.Errorf("%d starts, %d stops; want the one restart and no stop to a stopped body", starts, stops)
		}
	})
}

func TestAStopDuringARestartsStartIsSentOnceTheStartIsAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		console, f, ch, _ := limited(t, clipLimit)
		recordTo(t, console, ch, 28*time.Minute+5*time.Second)
		f.startHold = make(chan struct{})
		send(ch, Status{Clip: -1})
		answer := post(console, "/body/stop")
		synctest.Wait()
		if n := f.stops.Load(); n != 0 {
			t.Errorf("%d stops while the restart's start is in flight, want none yet", n)
		}
		close(f.startHold)
		synctest.Wait()
		<-answer
		if starts, stops := f.starts.Load(), f.stops.Load(); starts != 2 || stops != 1 {
			t.Errorf("%d starts, %d stops; want the restart's start, then the stop", starts, stops)
		}
	})
}

// downAfterRecording returns the console for one camera, "body", saved
// Connected, that came up recording, so its intent is recording, and then
// dropped, its one more try failing: the first failure, at the time
// returned. Called in the test's bubble.
func downAfterRecording(t *testing.T) (http.Handler, *scripted, time.Time) {
	t.Helper()
	cam, f := fed("body")
	console := New(t.Context(), []Named{cam}, saved(t, true))
	synctest.Wait()
	ch := f.watch(t, 0)
	send(ch, Status{Recording: true})
	f.failWatch(errors.New("getEvent: connection refused"))
	close(ch)
	synctest.Wait()
	if n := f.watches.Load(); n != 2 {
		t.Fatalf("%d tries, want the first and the one more after the drop", n)
	}
	return console, f, time.Now()
}

// tries checks, at time at, that f has been watched want times.
func tries(t *testing.T, f *scripted, at time.Time, want int32, why string) {
	t.Helper()
	time.Sleep(time.Until(at))
	synctest.Wait()
	if n := f.watches.Load(); n != want {
		t.Fatalf("%d tries, want %d: %s", n, want, why)
	}
}

// tile is the camera's state as a viewer connecting now is sent it. Called in
// the test's bubble.
func tile(t *testing.T, console http.Handler, name string) state {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pr, pw := io.Pipe()
	go func() {
		console.ServeHTTP(&pipeWriter{header: http.Header{}, body: pw}, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
		pw.Close()
	}()
	defer pr.Close()
	events := make(chan string, 64)
	go readEvents(bufio.NewScanner(pr), events)
	synctest.Wait()
	for len(events) > 0 {
		var s state
		if json.Unmarshal([]byte(<-events), &s) == nil && s.Name == name {
			return s
		}
	}
	t.Fatalf("no state of %s sent", name)
	return state{}
}

func TestACameraWhoseIntentIsRecordingIsTriedAgainAfterEachFailedTryBackingOffTo2Min(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		_, f, failed := downAfterRecording(t)
		want := f.watches.Load()
		for _, pause := range []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute, 2 * time.Minute} {
			due := failed.Add(pause)
			tries(t, f, due.Add(-time.Second), want, "no try 1 s before "+pause.String()+" after the last failure")
			want++
			tries(t, f, due.Add(time.Second), want, "a try "+pause.String()+" after the last failure")
			failed = due
		}
	})
}

func TestDisconnectEndsTheTriesOfACameraWhoseIntentIsRecording(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		console, f, failed := downAfterRecording(t)
		tries(t, f, failed.Add(16*time.Second), 3, "a try 15 s after the first failure")
		time.Sleep(5 * time.Second)
		disconnect(t, console)
		tries(t, f, time.Now().Add(time.Hour), 3, "none in the hour after the Disconnect")
	})
}

func TestAConnectDuringARetryPauseGivesOneTryInPlaceOfThePendingOne(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		console, f, failed := downAfterRecording(t)
		tries(t, f, failed.Add(16*time.Second), 3, "a try 15 s after the first failure")
		// The next is due 30 s after that try failed; a Connect 5 s into
		// the pause tries the camera at once, its first read held.
		time.Sleep(4 * time.Second)
		f.watchErr.Store(nil)
		answer := post(console, "/connect")
		synctest.Wait()
		if n := f.watches.Load(); n != 4 {
			t.Fatalf("%d tries, want the Connect's", n)
		}
		ch := f.watch(t, 0)
		tries(t, f, time.Now().Add(time.Minute), 4, "no try beside the Connect's, past when the pending one was due")
		send(ch, Status{Recording: true})
		if rep := connectAnswer(t, answer); rep.Error != "" || summary(rep.Cameras) != "body=recording" {
			t.Errorf("Connect's answer %+v, want the body up recording and no error", rep)
		}
		tries(t, f, time.Now().Add(time.Hour), 4, "none once the body is up")
	})
}

func TestAStopToACameraDownEndsItsTries(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		console, f, failed := downAfterRecording(t)
		tries(t, f, failed.Add(16*time.Second), 3, "a try 15 s after the first failure")
		states := ask(t, console, http.MethodPost, "/body/stop")
		if states[0].Error != "not connected" {
			t.Errorf("stop's answer: error %q, want not connected", states[0].Error)
		}
		tries(t, f, time.Now().Add(time.Hour), 3, "none once its intent is not recording")
		if n := f.stops.Load(); n != 0 {
			t.Errorf("%d stops, want none to a camera not connected", n)
		}
	})
}

func TestACameraStartedAtItsOwnButtonIsStartedAgainAtItsClipLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, f, ch, _ := limited(t, clipLimit)
		runClip(ch, 27*time.Minute+59*time.Second)
		time.Sleep(2 * time.Second)
		send(ch, Status{Clip: -1})
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want the clip started at the camera started again at its limit", n)
		}
	})
}

func TestACameraStoppedWhileDownThatStopsOnceBackShowsNoError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		body, f, _ := linked("body")
		console := New(t.Context(), []Named{body}, saved(t, true))
		synctest.Wait()
		ch := f.watch(t, 0)
		send(ch, Status{Recording: true})
		// The watch ends and the try waits for the camera, its link held.
		f.failWatch(errors.New("getEvent: context deadline exceeded"))
		close(ch)
		synctest.Wait()
		if states := ask(t, console, http.MethodPost, "/body/stop"); states[0].Error != "not connected" {
			t.Fatalf("stop's answer: error %q, want not connected", states[0].Error)
		}
		f.watchErr.Store(nil)
		ch = f.watch(t, time.Minute)
		send(ch, Status{Recording: true}) // back, still recording
		send(ch, Status{})                // stopped at the camera, as the user wants
		if s := tile(t, console, "body"); s.Error != "" {
			t.Errorf("tile's error %q once the body stops, want none: its intent is not recording", s.Error)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := f.starts.Load(); n != 0 {
			t.Errorf("%d starts, want none", n)
		}
		// Started at its own button, its intent is recording again, and a
		// stop short of a clip limit is a stop by itself.
		send(ch, Status{Recording: true})
		send(ch, Status{})
		if s := tile(t, console, "body"); s.Error != stoppedByItself {
			t.Errorf("tile's error %q, want %q after a clip started at the camera stops", s.Error, stoppedByItself)
		}
	})
}

// startingFromIntent returns the console for one camera, "phone", saved
// Connected, whose try waited for its precondition while a start set its
// intent to recording, and which came up idle and was started from its
// intent, that start held in flight; and its watch's channel. Called in the
// test's bubble.
func startingFromIntent(t *testing.T) (http.Handler, *scripted, chan Status) {
	t.Helper()
	cam, f := fed("phone")
	p := newAwaited("Blackmagic Camera")
	cam.Precondition = p
	console := New(t.Context(), []Named{cam}, saved(t, true))
	synctest.Wait()
	ask(t, console, http.MethodPost, "/phone/start")
	hold := make(chan struct{})
	f.startHold = hold
	t.Cleanup(func() {
		select {
		case <-hold:
		default:
			close(hold)
		}
	})
	close(p.holds)
	synctest.Wait()
	ch := f.watch(t, 0)
	send(ch, Status{})
	if n := f.starts.Load(); n != 1 {
		t.Fatalf("%d starts once the phone came up idle, want its start from its intent", n)
	}
	return console, f, ch
}

func TestAStopDuringAStartFromIntentIsSentOnceTheStartIsAnsweredAndTheCameraIsNotStartedAgain(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		console, f, ch := startingFromIntent(t)
		answer := post(console, "/phone/stop")
		synctest.Wait()
		if n := f.stops.Load(); n != 0 {
			t.Errorf("%d stops while the start is in flight, want none yet", n)
		}
		close(f.startHold)
		synctest.Wait()
		if len(answer) == 0 {
			t.Fatal("the stop has not answered once the start was")
		}
		<-answer
		if n := f.stops.Load(); n != 1 {
			t.Errorf("%d stops once the start is answered, want the stop sent", n)
		}
		send(ch, Status{Recording: true}) // the start lands
		send(ch, Status{})                // then the stop
		time.Sleep(time.Minute)
		synctest.Wait()
		if starts, stops := f.starts.Load(), f.stops.Load(); starts != 1 || stops != 1 {
			t.Errorf("%d starts, %d stops; want the start from intent and the stop, nothing more", starts, stops)
		}
		if s := tile(t, console, "phone"); s.Error != "" || s.recording() {
			t.Errorf("tile %+v, want idle with no error", s)
		}
	})
}

func TestAStartDuringAStartFromIntentSendsNoSecondStart(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		console, f, ch := startingFromIntent(t)
		answer := post(console, "/phone/start")
		synctest.Wait()
		close(f.startHold)
		synctest.Wait()
		if len(answer) == 0 {
			t.Fatal("the start has not answered once the start from intent was")
		}
		<-answer
		send(ch, Status{Recording: true})
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want only the start from intent", n)
		}
	})
}

func TestACameraStartedBeforeItIsOnIsStartedOnceATryBringsItUp(t *testing.T) {
	pending(t)
	synctest.Test(t, func(t *testing.T) {
		cam, f := fed("body")
		f.failWatch(errors.New("getEvent: connection refused")) // switched off
		console := New(t.Context(), []Named{cam}, saved(t, true))
		synctest.Wait()
		if states := ask(t, console, http.MethodPost, "/start"); states[0].Error != "starts when connected" {
			t.Errorf("Start all's answer: error %q, want starts when connected", states[0].Error)
		}
		synctest.Wait()
		failed := time.Now()
		tries(t, f, failed, 2, "the Connect's and the start's")
		tries(t, f, failed.Add(16*time.Second), 3, "a try 15 s after the start's failed")
		f.watchErr.Store(nil) // switched on
		ch := f.watch(t, 31*time.Second)
		send(ch, Status{})
		if n := f.starts.Load(); n != 1 {
			t.Errorf("%d starts, want it started once up", n)
		}
	})
}
