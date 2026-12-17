# Dev mode

Type `D` `E` `V` (within 5 seconds, outside form fields) to toggle dev mode; the flag persists across reloads. It
adds a dev section to the map window with:

- **Status bar** — the current grid cell and source-image pixel coordinates under the cursor, so screenshots and
  callouts share the same vocabulary.
- **Copy coordinates** — click anywhere on the map to copy `{ x: ..., y: ..., name: '...' }` to the clipboard, ready to
  paste into `secrets.js`.
