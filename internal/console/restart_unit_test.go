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
