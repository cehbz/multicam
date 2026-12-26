# TODO

Design and findings: KB node `projects/multicam.md`.

## Stories, in order
- [3 med, rated 2026-12-23] A 1080p heat run of each Sony body under the rig's lights, to the
  body's own stop, with the logger on: the clip length at the stop sets
  that body's `clip_limit`, and every heat warning the body reports
  before it stops (`cameraStatus` `Error`, `continuousError`
  `Overheating Warning`, or another) is recorded as a candidate heat
  signal; whether it stays on after a heat stop. Then heat resume: after
  a heat stop the body is resumed after a cool-down predicted from past
  cycles and the room's temperature (decisions in the KB node); whether
  the Pixel 3 XL can give the room's temperature (`adb shell dumpsys
  sensorservice` lists its sensors). First, a way to record
  the warnings without `heatlog`, the suspect in `getEvent`'s `camera
  error 1` (KB, Sony Camera Remote API).
- [3 med, rated 2026-12-23] Two-hour soak with all three cameras on their session power: link
  drops, heat, and whether the RX10M4 ends a clip before its 28m limit
  at the rig's 28-30 °C.
- [3 sm, rated 2026-12-23] Find what causes the brief drops of the Sony bodies during a long run
  (KB observation log, 2026-11-28), from the next run's `watch ended`
  log lines.
- [3 sm, rated 2026-12-23] Play a streamed picture again when the browser pauses it: the pending
  test `TestScriptPlaysAPausedStreamAgain`.
  In `streamed()` (`internal/console/page.html`), `video.onpause` plays it
  again and is cleared with `null`, and a `visibilitychange` listener
  plays a paused one.
- [3 sm, rated 2026-12-23] Less flicker (approved by the user): a feed counts as stalled after 5 s
  without a frame, not 2 s, and its last frame stays on screen. A spec
  change (`DESIGN.md`, Picture).
- [2 sm, rated 2026-12-23] Reload the console page when the server restarts.
- [2 med, rated 2026-12-23] Let the server see a player frozen in the browser.
- [2 sm, rated 2026-12-25] Find why the RX100M6's liveview pauses.
- [2 med, rated 2026-12-25] Keep the Mac's adb server from running on after a deploy (KB
  observation log, 2026-11-28). Leads: which devices it polls, whether a
  newer platform-tools skips them, and whether what starts the server
  stops it.
- [1 sm, rated 2026-12-25] Write to the KB what the two-hour rerun showed of the phones: the Pixel 9
  links at 480 Mb/s on the Dell's port, and the bridge's gotchas
  (`~/.claude/handoffs/*-multicam-handoff-after-rerun.md`, KB updates
  owed).
- [3 sm, rated 2026-12-23] Cold-start run of the rig: the Pixel 3 XL rebooted and unlocked once,
  the Sony bodies off, the Pixel 9 locked with Blackmagic Camera closed;
  then open the app, turn everything on and Connect. Check that the
  supervisor started at boot and the server restored its saved state.
  End with Stop all, then Disconnect.
- [2 sm, rated 2026-12-23] Disconnect while recording, and Disconnect during a Connect.
- [2 med, rated 2026-12-23] The camera's overheating flag on its tile: `continuousError` carrying
  `Overheating Warning` with `isContinued: true` in the Sony event
  stream; Blackmagic's equivalent unknown. When the RX100M6 shows its
  thermometer, read its state with `/data/local/tmp/readyprobe -iface cam2
  -nojoin`, which doesn't touch the link.
- [2 sm, rated 2026-12-23] Run the `scripts/phone-run.sh --foreground` deploy.
- [1 sm, rated 2026-12-23] Whether the RX10M4 keeps `startLiveview` listed while live (measured on
  the RX100M6 only).
- [1 sm, rated 2026-12-23] Close the idle TCP connection to the Pixel 9's port 4444 that stays
  open after Disconnect (lead: the Blackmagic client's transport sets no
  `IdleConnTimeout`).
- [1 sm, rated 2026-12-23] `TestSupervisorResetsTheCountAfterALongRun` failed once under load
  (14 starts, want 10; 0 of ~42 reruns). `date +%s` truncation lets a
  stalled quick run measure 2 s against the 2 s threshold. Print the
  supervisor log in the test's failure message to catch the evidence.
- [1 sm, rated 2026-12-23, blocked: the overheating flag, and the user agreeing] Delete the throwaway files on the phone, once agreed (`readyprobe`
  after the overheating flag):
  `/data/local/tmp/{readyprobe,coldcap.sh,linkprobe,lp.sh,wpactl}`,
  `/data/local/tmp/mc/coldcap.*.pcap`, and in `/data/local/tmp/mc`:
  `t.sh`, `rep.sh`, `links-reloc.sh`, `sony-only.toml` and the Termux-era
  `rig.sh`, `links.sh`, `notify.sh`, `links.conf`, `*.pid` and logs.
- [2 sm, rated 2026-12-23] The Sony interface adds fail at boot (`add interface: netlink receive:
  resource temporarily unavailable`, while the Wi-Fi driver was
  starting); Connect again, or a start to the body, which then tries it
  on a backoff, works around it. Next step: on a boot, time the add
  attempts to the millisecond against dmesg.
- [2 med, rated 2026-12-23] A Sony body asleep with its network off the air: the join fails with
  `P2P-GROUP-FORMATION-FAILURE`. A body whose intent is recording is
  tried again on a backoff up to 2 min and started once awake; any other
  stays Disconnected until Connect again or a start to it.
- [2 med, rated 2026-12-23] A 4K heat and clip-length run of the RX100M6, as in the 1080p heat run; then a
  clip limit per format if 4K is to be restarted at its stop.

Regroup after these. Candidates:
- [2 med, rated 2026-12-23] A parked format and a recording format per camera, switched at Start and
  back at Stop, so the RX100M6 idles in 1080p and can still take short 4K
  clips.
- [2 lg, rated 2026-12-23] Exposure, focus and zoom controls (probe both bodies in Manual mode first
  for `setShutterSpeed`, `setFNumber`, `setFocusMode`).
- [2 sm, rated 2026-12-23] Multi-hour power: a dummy battery in each Sony body, the phone on a
  charger.

## Nice to have
- [2 med, rated 2026-12-23] Both cameras on one 2.4 GHz channel, so their liveview isn't time-sliced:
  find out whether the Sony bodies can be made to use a set Wi-Fi channel.
  Measured with both connected: 24.8 and 24.7 fps when both were on
  channel 1, 6.4 and 10.5 fps on channels 1 and 11.
- [1 sm, rated 2026-12-23] Stream quality for the Pixel 9's picture: the SRT platform's bitrate and
  size are set by hand on the phone; a test target of 720p30 H.264 at
  2.5 Mbit/s was agreed and not run.
- [1 med, rated 2026-12-23] The Pixel 9 as a camera while Blackmagic Camera is not in front: nothing
  is handled.
