package sony

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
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

// The error that ends a watch is logged, since the watch's channel closing
// carries no reason.
func TestAWatchEndedByAFailedPollLogsItsError(t *testing.T) {
	fake := sonytest.NewCamera(t)
	cam := newCamera(t, fake)
	var buf bytes.Buffer
	cam.Log = slog.New(slog.NewTextHandler(&buf, nil))
	ch, err := cam.Watch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	receive(t, ch)
	fake.PushError(40401, "Camera Not Ready")
	for range ch {
	}
	if got := buf.String(); !strings.Contains(got, "watch ended") || !strings.Contains(got, "40401") {
		t.Errorf("log %q, want the watch's end with the camera's error 40401", got)
	}
}
