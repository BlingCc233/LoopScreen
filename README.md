# LoopScreen

LoopScreen is a cross-platform ambient video loop player built with Wails v3.
It is designed for quiet fullscreen room displays, wall screens, and other
always-on visual setups where playback should feel continuous and unobtrusive.

## Features

- Frameless rounded window with macOS-style traffic light controls.
- Window controls and info bar auto-hide after pointer inactivity.
- Drag-and-drop video or folder loading.
- Native context menu for playback and window actions.
- Fullscreen, fit, fill, mute, previous, and next controls.
- Local media server with range request support for large video files.
- Hardware-accelerated system WebView playback where supported.
- Compatibility handling for `hev1` HEVC MP4/MOV/M4V files by preparing an
  `hvc1` playback copy in the user cache.
- Clean loop-boundary guard to avoid stale WebView video surfaces flashing
  frames from other files during repeat playback.

## Download

Release builds are published from GitHub Actions when a `v*` tag is pushed.
The release workflow builds:

- macOS arm64 DMG
- Linux amd64 tarball
- Windows amd64 executable

Each release also includes `SHA256SUMS.txt`.

## Development

Requirements:

- Go 1.25 or newer
- Node.js 22 or newer
- Wails v3 CLI

Install the Wails CLI:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0-alpha.90
```

Install frontend dependencies:

```sh
cd frontend
npm ci
```

Run in development mode:

```sh
wails3 dev
```

Run tests:

```sh
go test ./...
```

Build a local production package for the current platform:

```sh
wails3 task package
```

## Release

Create and push a version tag:

```sh
git tag -a v1.0.0 -m "LoopScreen v1.0.0"
git push origin main
git push origin v1.0.0
```

The release workflow is defined in `.github/workflows/release.yml`.

## Notes

LoopScreen uses the system WebView on each platform, so codec support still
depends on the operating system and installed media stack. The app includes
extra handling for common HEVC files whose MP4 sample entry is marked as
`hev1`, which some system WebViews reject even when the same video can be
decoded by the platform.
