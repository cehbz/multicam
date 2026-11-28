package console

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// stalled is a camera whose Watch makes its first read synchronously and
// never gets an answer: it returns only when its context ends.
type stalled struct{ reading atomic.Bool }

func (c *stalled) StartRecording(context.Context) error { return nil }
func (c *stalled) StopRecording(context.Context) error  { return nil }
func (c *stalled) Watch(ctx context.Context) (<-chan Status, error) {
	c.reading.Store(true)
	defer c.reading.Store(false)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestALinkLostDuringAFirstReadInFlightEndsTheTry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cam := &stalled{}
		l := &fakeLink{}
		body := Named{Name: "body", Picture: Streamed{Path: "body"}, Camera: cam, Link: l}
		console := New(t.Context(), []Named{body}, saved(t, false))
		synctest.Wait()
		answer := post(console, "/connect")
		synctest.Wait()
		if !cam.reading.Load() {
			t.Fatal("the first read is not in flight")
		}
		lostErr := errors.New("wlan1: lost DIRECT-a: CTRL-EVENT-DISCONNECTED")
		l.last().lose(lostErr)
		synctest.Wait()
		if cam.reading.Load() {
			t.Error("the first read still runs after the link was lost")
		}
		if len(answer) == 0 {
			t.Fatal("Connect has not answered: the try did not end at the link's loss")
		}
		rep := connectAnswer(t, answer)
		if summary(rep.Cameras) != "body=off!" || rep.Cameras[0].Error != lostErr.Error() {
			t.Errorf("answer %+v, want the body off with the link's error", rep)
		}
	})
}
