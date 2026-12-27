# Architecture

```mermaid
flowchart LR
  subgraph Tiles
    GS[pubg.gs tile CDN] --> FT[scripts/fetch-tiles.sh<br>curl]
    FT --> PYR[WebP pyramid + info.json<br>web/public/assets/tiles/]
    PNG[assets/maps/*.png] --> BT[scripts/build-tiles.sh<br>vips dzsave]
    BT --> PYR
  end
  subgraph App
    PYR --> VITE[Vite + Vue 3 SPA]
    VITE --> LEAF[Leaflet on L.CRS.Simple<br>grid / secrets / dev tools]
  end
  subgraph Deploy
    VITE --> DOCKER[docker/Dockerfile] --> SERVER[Go static server :8080<br>distroless] --> HELM[helm/pubg-map] --> K8S[Kubernetes]
  end
```

```
├── assets/maps/           source PNGs (not committed; see "[Bringing your own maps](MAPS.md#bringing-your-own-maps)")
├── scripts/fetch-tiles.sh sync tile pyramids from pubg.gs, skips up-to-date maps
├── scripts/build-vehicles.mjs vehicle spawn spots and chances from pubg.gs level dumps
├── scripts/build-tiles.sh PNG -> WebP pyramid via libvips, idempotent
├── scripts/build-og.sh    link preview images (web/public/og) from the tiles
├── scripts/parity/        differential check of the image's server against the last nginx image
├── web/                   Vue 3 + Leaflet SPA (Vite, PWA)
│   ├── public/assets/tiles/  generated tile pyramids, committed
│   ├── seo/               static page per map, sitemap, robots.txt, 404 (Vite plugin)
│   ├── src/components/    map viewer with edge labels, floating map window, status bar
│   ├── src/composables/   leaflet map, floating window, hotkeys, dev mode, dev tools, persistent refs
│   ├── src/lib/           grid, secrets, tiles, smooth zoom, dev tools, usage counting (stats.js)
│   ├── src/data/          map registry (maps.js) and secret rooms (secrets.js)
│   └── tests/             Vitest suites mirroring src/
├── cmd/pubg-map/          the static file server the image runs (serve, healthcheck)
├── internal/server/       its rules: pages, redirects, 404, cache policy, headers, gzip, ranges
├── overlay/               Electron in-game overlay (Windows)
├── docker/                Dockerfile, docker-compose.yml
├── helm/pubg-map/         Helm chart
└── Taskfile.yml           all entry points: task --list
```

## Why it exists

PUBG community resources are scattered across PNG dumps, Reddit threads, and dead wikis. The official assets are
gorgeous — until you try to actually *use* them. Open one in a browser and your tab dies; open it in an image viewer and
you lose the grid, the coordinates, and any community knowledge layered on top.

`pubg-map` treats those assets the way Mapbox treats a city: tile them, project them onto `L.CRS.Simple`, and let
Leaflet do what it does best. Then layer game data on top.
