# pubg-map

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-dark.svg">
    <img src=".github/assets/banner-light.svg" width="830" alt="pubg-map: Battlegrounds maps with deep zoom and a live grid">
  </picture>
  <br>
  <a href="https://github.com/topics/vue"><img src="https://img.shields.io/badge/Vue-9A7400?style=flat" alt="Vue"></a>
  <a href="https://github.com/topics/leaflet"><img src="https://img.shields.io/badge/Leaflet-9A7400?style=flat" alt="Leaflet"></a>
  <a href="https://github.com/topics/pwa"><img src="https://img.shields.io/badge/PWA-9A7400?style=flat" alt="PWA"></a>
  <a href="https://github.com/adzpm/pubg-map/releases"><img src="https://img.shields.io/github/v/release/adzpm/pubg-map?color=EEEEFB&amp;label=release&amp;labelColor=1A1AC8&amp;style=flat" alt="Latest release"></a>
  <a href="docs"><img src="https://img.shields.io/badge/docs-1A1AC8?style=flat" alt="Documentation"></a>
  <a href="https://github.com/adzpm/pubg-map/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/adzpm/pubg-map/ci.yml?label=ci&amp;labelColor=1A1AC8&amp;style=flat&amp;branch=main" alt="Build status"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/adzpm/pubg-map?color=EEEEFB&amp;label=license&amp;labelColor=1A1AC8&amp;style=flat" alt="License"></a>
  <a href="https://pubg.adz.pm"><img src="https://img.shields.io/badge/site-pubg.adz.pm-EEEEFB?labelColor=1A1AC8&amp;style=flat" alt="site: pubg.adz.pm"></a>
</p>

Maps of PUBG: Battlegrounds for your browser. pubg-map tiles the map imagery so you can zoom from
the whole island down to a single roof, keeps a coordinate grid over it, and marks the secret rooms and the vehicle
spawns. You can also lay it over the game with the in-game overlay.

<p>
  <img src="screenshot.png" width="830" alt="pubg-map: Erangel with the grid and the secret rooms on, and the map window listing the nine maps and the layers">
</p>

The live site: [pubg.adz.pm](https://pubg.adz.pm).

## Quick start

Open [pubg.adz.pm](https://pubg.adz.pm). To run it on your own machine:

```sh
git clone https://github.com/adzpm/pubg-map.git
cd pubg-map
task dev
```

The dev server starts on [http://localhost:5180](http://localhost:5180) with HMR.

## What it does

- **[All 9 Battlegrounds maps](docs/FEATURES.md)**, in deep-zoom tiles synced from [pubg.gs](https://pubg.gs/maps/).
- **[A live grid](docs/FEATURES.md)** with the square under the cursor lit up, 1 km per cell.
- **[Secret rooms and vehicle spawns](docs/FEATURES.md)** as layers you switch with `R` and `V`.
- **[A floating map window](docs/FEATURES.md)** with the map picker and the layers, and a keycap for every shortcut.
- **[A page per map](docs/FEATURES.md)** (`/erangel`, `/taego`, …) and offline caching as a PWA.
- **[A hidden dev mode](docs/DEV-MODE.md)** that copies coordinates with a click.
- **[An in-game overlay](#in-game-overlay)** for Windows.

## Installation

Prerequisites: [Node.js](https://nodejs.org) >= 24 and [Task](https://taskfile.dev). `curl` is needed to refresh the
tiles, `libvips` only to tile your own PNGs, [Go](https://go.dev) 1.27 only for the image's server: to run it locally
(`task serve`) and to test, lint and compare it (`task go:test`, `task go:lint`, `task parity`).

Without Task:

```sh
cd web
npm install
npm run dev
```

`task build` produces the production bundle in `web/dist/`, `task preview` serves it locally.

To run it in Docker or on Kubernetes, see [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md).

## Usage

Pick a map with `1`–`9`, toggle the grid with `G`, the secret rooms with `R`, the vehicle spawns with `V`, and fold
the map window with `F`. Every map has its own address you can bookmark. Everything the app does:
[docs/FEATURES.md](docs/FEATURES.md).

The maps come from [pubg.gs](https://pubg.gs/maps/); `task tiles:fetch` brings them up to date, and you can tile your
own PNGs too: [docs/MAPS.md](docs/MAPS.md).

## In-game overlay

`overlay/` contains a frameless, always-on-top Electron overlay that projects the site over your game,
Discord-style — toggle it with the global `Alt+M` hotkey. A Windows x64 installer and a portable `.exe` are
attached to each [GitHub Release](https://github.com/adzpm/pubg-map/releases) (run PUBG in borderless
windowed mode — no overlay can draw over exclusive fullscreen). Run it locally with `task electron:dev`,
build the binaries with `task electron:build`. Details in [`overlay/README.md`](overlay/README.md).

## Usage counting

The published site, [pubg.adz.pm](https://pubg.adz.pm), counts its use anonymously so we can see whether it is used
and for what. It goes to the site owner's own [Umami](https://umami.is) at `stats.adz.pm`, no third party, and is
sent by [`web/src/lib/stats.js`](web/src/lib/stats.js), the only code that talks to it.

- **What is counted:** a page view when the app has loaded (the map's address, the page title, the screen size, the
  browser language and the origin of the referring site, if it is a public one), a map picked and how (list, key or
  Back), a layer switched on or off and how, the first pan or zoom on each map, the About section opened, dev mode
  switched, the app installed, and the time the page was in the foreground (rounded to 10 seconds, sent when it is
  hidden or closed, never twice for the same time) with whether it runs in a browser tab, as an installed app or in
  the overlay. At most 15 requests a page load.
- **What is not:** no cookie and no identifier of our own; nothing you type, no position or square on the map, no
  query string or fragment, no full referrer, no error messages.
- **What Umami adds on its server:** from the request it works out the browser, the operating system and the device
  type, and from the address the country, region and city (with its built-in GeoIP database). It stores those, not
  the address. It tells visits apart by a hash of address and browser with a salt that changes every month.
- **How to turn it off:** turn on Do Not Track or Global Privacy Control in your browser, or run
  `localStorage.setItem('umami.disabled', '1')` in the console on the site; in the overlay, untick it in the tray
  menu. A local run, a preview or a fork's deployment sends nothing: only the host `pubg.adz.pm` counts.

## Credits

Map imagery is extracted from the game by [pubg.gs](https://pubg.gs/maps/).
Earlier tile sets came from the official [pubg/api-assets](https://github.com/pubg/api-assets) repository, which has
not been updated since patch 31.2 (October 2024).

## Documentation

| Page | What it covers |
|---|---|
| [Features](docs/FEATURES.md) | every map, layer, shortcut and what the build writes |
| [Maps](docs/MAPS.md) | updating the tiles from pubg.gs, bringing your own maps |
| [Dev mode](docs/DEV-MODE.md) | the status bar and the coordinate copy tool |
| [Architecture](docs/ARCHITECTURE.md) | how tiles, app and deployment fit, the repository layout, why it exists |
| [Deployment](docs/DEPLOYMENT.md) | the image, Docker, the Helm chart and its values |
| [Development](docs/DEVELOPMENT.md) | lint, format, tests, CI and releases |
| [Helm chart](helm/pubg-map/README.md) | the chart's full reference |
| [Overlay](overlay/README.md) | the Electron overlay for Windows |

## Contributing

Issues and pull requests are welcome. CI runs `npm run lint`, `npm run format:check`, `npm run test` and
`npm run build` in `web/`, vets, tests and lints the Go server, builds the overlay, builds the Docker image and scans it
with Trivy, and lints and templates the Helm chart. Locally, `task lint`, `task test` and `task build` run the same web
steps, `task go:test` and `task go:lint` the Go ones, `task format` fixes what `format:check` reports, and
`task --list` shows every entry point. More in [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md), and how the pieces fit in
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Feedback

A secret room in the wrong place, a map out of date, or a square that reads wrong?
[Open an issue](https://github.com/adzpm/pubg-map/issues) with the map and the square.

## License

The code is released under the [MIT License](LICENSE). Map imagery and other PUBG: Battlegrounds assets are the
property of KRAFTON, Inc. — the MIT license does not cover them.

---

[adz.pm](https://adz.pm)
