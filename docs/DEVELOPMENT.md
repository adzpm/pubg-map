# Development

## Testing & quality

```sh
task lint       # eslint (flat config, vue + prettier-compat)
task format     # prettier --write
task test       # vitest, jsdom + @vue/test-utils
```

Tests live in `web/tests/` mirroring `src/`; `npm run coverage` adds a V8 coverage report and `npm run test:watch`
keeps Vitest running. CI runs `lint`, `format:check`, `test` and `build` on Node 26, builds the Docker image, and
lints/templates the Helm chart on every pull request and push to `main`. Tagged `vX.Y.Z` releases push the multi-arch
image to `registry.adz.pm/adzpm/pubg-map`, push the chart to `oci://registry.adz.pm/adzpm/charts/pubg-map` and create a
GitHub Release with the Windows x64 overlay binaries attached.

`registry.adz.pm` is the self-hosted registry the deployment at `pubg.adz.pm` pulls from. The release pushes as the
registry user in the repo secrets `REGISTRY_USERNAME` and `REGISTRY_PASSWORD` (one that may push to `adzpm/**`; without
them the release fails). The registry is private; it and its users live in adzpm/provisioning.
