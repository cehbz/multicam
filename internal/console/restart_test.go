package console

import (
	"errors"
	"net/http"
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
		pending(t)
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
		pending(t)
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
		pending(t)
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
		pending(t)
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
		pending(t)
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

func TestARestartDueHoldsAcrossADrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pending(t)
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
		pending(t)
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
		pending(t)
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
		pending(t)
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
		pending(t)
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
		pending(t)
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
		pending(t)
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
