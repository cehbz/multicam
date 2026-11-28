package sony

import (
	"slices"
	"testing"
	"time"

	"github.com/cehbz/multicam/internal/sony/sonytest"
)

func TestAWatchedStartWhileNotIdleWaitsForIdleThenTheGap(t *testing.T) {
	fake := sonytest.NewCamera(t)
	cam := newCamera(t, fake)
	cam.StartGap = 300 * time.Millisecond
	ch, err := cam.Watch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	receive(t, ch)
	fake.Push("MovieWaitRecStop")
	receive(t, ch)
	started := make(chan error, 1)
	go func() { started <- cam.StartRecording(t.Context()) }()
	time.Sleep(150 * time.Millisecond)
	if slices.Contains(fake.Calls(), "startMovieRec@1.0") {
		t.Fatal("startMovieRec sent before the body was IDLE")
	}
	idle := time.Now()
	fake.Push("IDLE")
	receive(t, ch)
	time.Sleep(100 * time.Millisecond)
	if slices.Contains(fake.Calls(), "startMovieRec@1.0") {
		t.Fatal("startMovieRec sent within the gap after IDLE")
	}
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if got := time.Since(idle); got < cam.StartGap {
		t.Errorf("startMovieRec sent %v after IDLE, want at least %v", got, cam.StartGap)
	}
	if !slices.Contains(fake.Calls(), "startMovieRec@1.0") {
		t.Error("startMovieRec never sent")
	}
}
