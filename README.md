# multicam

Wireless monitor and record control for a three-camera rig, from a browser on a dedicated Android phone.

## What

multicam runs a rig of two Sony compacts, an RX10M4 and an RX100M6, and a Pixel 9 Pro XL running Blackmagic Camera. A server on a rooted Pixel 3 XL, the bridge phone, joins each Sony body's own Wi-Fi network, reaches the Pixel 9 over the home Wi-Fi, and serves a console in the bridge phone's browser that shows each camera's live picture on a tile and starts and stops the cameras together or one at a time. Record start and stop is the minimum the rig needs; exposure, focus and zoom, where each body allows them, are the goal beyond it.

## Why

For personal multi-camera video shoots. Before multicam each camera was run on its own by hand, which ran into the cameras' clip-length limits and left no way to monitor the three together.

## How

A Go server, built without cgo for Android on arm64, runs as root on the bridge phone, started at boot and restarted by a Magisk `service.d` script (`phone/multicam.sh`). The phone's internal radio carries all three links: the home Wi-Fi, and each Sony body as a Wi-Fi Direct client on an interface with its own wpa_supplicant and policy route. The Sony bodies are driven over Sony's legacy Camera Remote API, with a `getEvent` long poll for their state; their liveview is relayed to the page as MJPEG. The Pixel 9 is found over mDNS and driven through Blackmagic Camera's REST API and its WebSocket events; its livestream goes over SRT to [MediaMTX](https://github.com/bluenviron/mediamtx), which the server runs beside it and the page plays over WebRTC (WHEP). The server pushes every state change to the page as server-sent events, and a tap shows its intent at once rather than waiting for the camera. The console is an installable web app. The rig is described in a TOML file ([multicam.example.toml](multicam.example.toml)). Libraries: [BurntSushi/toml](https://github.com/BurntSushi/toml), [coder/websocket](https://github.com/coder/websocket), [insomniacslk/dhcp](https://github.com/insomniacslk/dhcp), [mdlayher/netlink](https://github.com/mdlayher/netlink) and [genetlink](https://github.com/mdlayher/genetlink), [vishvananda/netlink](https://github.com/vishvananda/netlink), and golang.org/x/net and x/sys. The domain model is in [DESIGN.md](DESIGN.md).

## How it differs

The alternative it replaces is running each camera by hand. Against the other ways looked at: OpenMemories Tweak lifts Sony's clip limit on the body itself, but it needs the PMCA app platform, which neither body has; multicam instead starts a clip again when a body ends one at its clip limit. A travel router per camera, or a single-board computer or the phone with USB Wi-Fi dongles, would bridge the cameras' own networks with extra hardware; multicam carries all three links on the bridge phone's internal radio. Driving the Pixel 9 over adb, with scrcpy for its screen and a key event for its camera app's record toggle, gives neither a discrete start and stop nor the recording state; Blackmagic Camera's REST API and livestream give both, and the picture.

## What it doesn't do

It starts and stops recording and shows the pictures; exposure, focus and zoom aren't controlled yet. The Pixel 9 is a camera only while Blackmagic Camera is open and in front on it. A camera that stops short of its clip limit, ended by the body or by its own button, stays stopped, its tile saying it stopped by itself. Disconnect leaves the cameras recording. Camera links and the Pixel 9's livestream need Linux, so on another system the server drives only a Sony body the system already routes to.

## More

- Design: [DESIGN.md](DESIGN.md)
- Config: copy [multicam.example.toml](multicam.example.toml) to `multicam.phone.toml` (not checked in) and fill in each Sony body's network and password, and the phone's Blackmagic Camera ID
- Run: `multicam [config.toml]` (default `multicam.toml` in the working directory); the console is at `http://localhost:8080/`
- Build for the phone: `CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build ./cmd/multicam`
- Deploy to the phone over adb: `scripts/phone-run.sh [--foreground]`
- Probe a Sony body from a Mac: `scripts/probe-camera.sh <body> <ssid> [-record -zoom]` joins the Mac to the body's network, runs `cmd/sonyprobe` and restores the Mac's Wi-Fi
- Sony's Camera Remote API reference and development guide: [docs/sony](docs/sony)
- Tests: `go test ./...`
- Backlog: [TODO.md](TODO.md)
