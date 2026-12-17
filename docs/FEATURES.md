# Features

- **All 9 Battlegrounds maps** — Erangel, Miramar, Vikendi, Taego, Deston, Rondo, Sanhok, Paramo, Karakin.
- **Deep-zoom tiles, kept current** — 256px WebP pyramids (8192px per map) synced from [pubg.gs](https://pubg.gs/maps/),
  which extracts the imagery from the live game build, so panning and zooming stays sharp from the world view down to
  the pixel. The ~12k tiles are committed, so cloning the repo is all you need; each tile set carries a version that
  busts browser and PWA caches when the maps are refreshed.
- **Live grid + cell highlight** — main grid (A–H × 1–8 on the big maps, scaled down to 2×2 on Karakin) plus 10×
  sub-divisions, each cell 1 km in-game. Column letters and row numbers stay pinned to the screen edges at any zoom, and
  the square under the cursor lights up there and in the map window.
- **Floating map window** — map picker, layers and the current square in one window you can drag anywhere (it sticks
  to screen edges) and fold into a single bar; it remembers where you left it. Every shortcut is shown as a keycap next to
  its control: `1`–`9` pick a map, `G` toggles the grid, `R` the secret rooms, `V` vehicle spawns, `F` folds the
  window; inside the overlay
  the window also lists `Alt+M` and `Esc`.
- **Secret-rooms layer** — 117 rooms on Erangel, Miramar, Taego, Deston, Rondo, Paramo and Vikendi, checked against the
  game's own loot data where it exposes them and against the map imagery elsewhere.
- **Vehicle spawns layer** — every spawn point from the game files with its chance written on it (vehicles per match
  divided by the group's spawn points); fixed spawns that get a vehicle every match are drawn solid, boats and gliders
  have their own colours. Off by default, `V` toggles it. `task vehicles:build` refreshes the data after a patch.
- **A page per map** — every map has its own address (`/erangel`, `/taego`, …) that can be linked and bookmarked. The
  build writes a static page for each with its own title, description, text, link preview image and structured data,
  plus `sitemap.xml`, `robots.txt` and a real 404 page, so search engines index the maps separately.
- **PWA offline caching** — `vite-plugin-pwa` precaches the app shell and caches map tiles at runtime, so the maps you
  have opened keep working without a connection.
- **Smooth zoom** — a custom Leaflet handler replaces the stepped scroll-wheel zoom with a fluent, fractional one.
- **Hidden dev mode** — type `D` `E` `V` to unlock a status bar with cell/pixel coordinates and a
  copy-coordinates click tool.
