<div align="center">
  <img src="Lumen_icon.png" alt="Lúmen logo" width="128">
  <h1>Lúmen</h1>
  <p>A lightweight, customizable native Windows music player built with Go.</p>
  <p><a href="../../releases/latest">Download the latest release</a></p>
</div>

## Features

- Local audio playback, local playlists and an equalizer for supported files.
- Optional Spotify Premium integration through Spotify Soloist and the Web API.
- Spotify search, playlists and playback queue.
- Customizable visualizers, 14 themes, fonts and interaction sounds.
- Borderless window, immersive mode and portable Windows x64 executable.
- No bundled browser or Node.js runtime.

## Getting started

1. Download the Windows ZIP from [Releases](../../releases).
2. Extract it and open `Lumen.exe`.
3. For local playback, select Local and add files or folders.

Spotify is optional. For Spotify playback, use your own Premium account, download [Soloist for Windows x86_64](https://developer.spotify.com/documentation/soloist/reference/downloads-and-updates) from Spotify and extract its official distribution alongside `Lumen.exe`. Generate your own Soloist key and configure your own Spotify Web API application in the [Developer Dashboard](https://developer.spotify.com/dashboard). Register `http://127.0.0.1:43891/callback` as the redirect URI. Follow [the full Spanish setup guide](LEEME.txt) or the in-app help (`?`). Soloist is not bundled or redistributed here. Availability is subject to Spotify's current terms, access rules and platform support.

## Build from source

Use Go 1.23 or newer on Windows x64. Open PowerShell in this repository and run:

```powershell
go build -trimpath -ldflags="-H windowsgui -s -w" -o Lumen.exe .\main.go
```

The command above builds the Go source; to also include the `.syso` icon resource, build the entire package instead:

```powershell
$env:GO111MODULE = "off"
go build -trimpath -ldflags="-H windowsgui -s -w" -o Lumen.exe .
```

Keep `lumen_windows_amd64.syso` in the source directory for the package build.

## Privacy and limitations

User preferences and account data live in `%APPDATA%\Lumen`. Never share this directory, tokens or keys. The release contains no user configuration or Soloist binary. The executable is unsigned. The local equalizer is not real-time DSP. Visualizers may capture other system sounds. See [LEEME.txt](LEEME.txt) for details.

## License and status

The project license has not yet been selected. `GO_LICENSE.txt` is the Go license, not a license for Lúmen's own source. Lúmen is an independent project, not affiliated with or endorsed by Spotify. Review Spotify's applicable terms and permissions before public distribution.
