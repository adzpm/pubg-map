# Maps

## Updating the maps

```sh
task tiles:fetch                       # every map whose remote version changed
task tiles:fetch -- rondo taego        # only these maps
task tiles:fetch -- --force erangel    # re-download even if up to date
```

`scripts/fetch-tiles.sh` reads each map's tile manifest from `https://pubg.gs/maps/<id>/` (CDN URL, zoom levels, size
and a content hash), downloads the full z0–5 pyramid, remaps it from the remote `{z}/{x}/{y}` to our `{z}/{y}/{x}`
layout, checks that every tile is present and is a WebP, and only then swaps the directory in. The hash is written to
`info.json` as `version`; the app appends it to tile URLs (`?v=<hash>`), so the year-long immutable cache on tiles never
serves an outdated map. After an update, re-check secret-room coordinates on reworked areas.

The link preview images are cut from the tiles; run `task og:build` after a map changes noticeably.

## Bringing your own maps

1. Drop a high-resolution PNG into `assets/maps/`. Filename = map id (lowercased): `erangel.png`, `karakin.png`, ...
2. Run `task tiles:generate`. Tiles land in `web/public/assets/tiles/<id>/{z}/{y}/{x}.webp` plus an `info.json` with
   the source dimensions. Already-tiled maps are skipped; `task tiles:lint` lists PNGs that have no tiles yet.
3. Add an entry in [`web/src/data/maps.js`](../web/src/data/maps.js) — the `cells` value defines the grid (Erangel is
   `8×8`, Karakin is `2×2`, each cell maps to 1 km in-game).
4. (Optional) Add secret-room coordinates to [`web/src/data/secrets.js`](../web/src/data/secrets.js). Coordinates are in
   source-image pixels — the dev-mode click tool copies them in exactly the format `secrets.js` expects.
