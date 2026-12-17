# Development

## Testing & quality

```sh
task lint       # eslint (flat config, vue + prettier-compat)
task format     # prettier --write
task test       # vitest, jsdom + @vue/test-utils
```

Tests live in `web/tests/` mirroring `src/`; `npm run coverage` adds a V8 coverage report and `npm run test:watch`
keeps Vitest running.

The image serves the site with a small Go server (`cmd/pubg-map`, `internal/server`; Go 1.27, standard library only):

```sh
task serve      # build the site and serve web/dist with it on :8080, as the image does
task go:test    # go vet, go test -race
task go:lint    # golangci-lint v2.16.0 (.golangci.yml), formatting included
task go:fmt     # gofmt + goimports
task go:vuln    # govulncheck v1.11.0: known vulnerabilities in the Go standard library the code calls
task parity     # build the working tree's image and the last nginx one (v0.3.5), compare them request by request
```

`task parity` sends about 1400 requests to both images (every kind of address, hostile paths, gzip, ranges,
conditional requests, other methods) and compares status, headers and body; the differences that are intended are
listed with their reason in [`scripts/parity/main.go`](../scripts/parity/main.go), any other fails it.

CI runs `lint`, `format:check`, `test` and `build` on Node 26, vets, tests, lints and govulnchecks the Go code, scans
the npm lockfiles with Trivy, builds the Docker image and scans it (which is where Trivy sees the Go standard library),
and lints/templates the Helm chart on every pull request and push to `main`. Tagged `vX.Y.Z` releases push the multi-arch image to `registry.adz.pm/adzpm/pubg-map`, push the
chart to `oci://registry.adz.pm/adzpm/charts/pubg-map` and create a GitHub Release with the Windows x64 overlay
binaries attached.

`registry.adz.pm` is the self-hosted registry the deployment at `pubg.adz.pm` pulls from. The release pushes as the
registry user in the repo secrets `REGISTRY_USERNAME` and `REGISTRY_PASSWORD` (one that may push to `adzpm/**`; without
them the release fails). The registry is private; it and its users live in adzpm/provisioning.
