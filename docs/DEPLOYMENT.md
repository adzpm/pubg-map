# Deployment

The production image is a three-stage build: `node:26.15.1-alpine` builds the bundle, `golang:1.27.5-alpine3.25`
builds the static file server (`cmd/pubg-map`, standard library only), and `gcr.io/distroless/static-debian13:nonroot`
runs it: the server binary, the site and the full tile tree, nothing else (no shell, no package manager). It serves on
port 8080 as uid 65532 with a `GET /healthz` endpoint answering `ok`; the image's `HEALTHCHECK` runs
`pubg-map healthcheck`, which asks that endpoint.

The server holds every rule of the site: the pages (`/` and `/<map>` from their prerendered `index.html`, `/<map>/`,
`/index.html` and `/<map>/index.html` redirected to one address), the 404 page, the cache policy per path, the security
headers, gzip for text, conditional and range requests. Each rule is commented in
[`internal/server`](../internal/server) with the reason it exists. It logs one line per request to stdout in nginx's
`main` format (probes and tiles excepted) and shuts down gracefully on `SIGTERM`. `LISTEN` (default `:8080`) and
`WEB_DIR` (default `/app/web` in the image) configure it, and `MAX_CONNS` (default 256, `0` for no cap) caps the
connections it serves at once: a client that stops reading costs it up to about 125 KiB of kernel and Go memory, so
without a cap a flood of such clients gets a 128 MiB container OOM-killed. Further connections wait until one closes,
and no connection keeps a slot for more than 30 s unless its client makes progress.

The cap bounds the memory of stalled downloads, not of everything a client can send: requests pipelined faster than
the server reads them sit in kernel buffers outside it. The server is meant to sit behind a reverse proxy that sends
one request per connection and opens it only once it has the whole request, as traefik does in production. Exposed
directly, the cap can be filled by cheap idle clients (connect and send nothing, or trickle the headers), which
starves everyone else; there, put a proxy in front or set `MAX_CONNS=0`.

`HEALTH_LISTEN` (default `:8081`) is a second listener for the liveness probe. It answers `/healthz` to `GET` and
`HEAD` and every other request with 404, except `OPTIONS *`, which net/http itself answers with an empty 200. It logs
nothing and is outside the connection cap. A flood that fills the cap therefore fails readiness on the main port, which
takes the pod out of the Service until the queue has drained, but does not get it restarted. If either listener cannot bind, the server exits with an error. `/healthz` on the main port answers as
before, and the image's `HEALTHCHECK` (`pubg-map healthcheck`) asks that one, on `LISTEN`: Docker only reports the
health status and restarts nothing on it, so it should say whether the site answers.

## Docker

Build and run locally:

```sh
task docker:build   # docker build -f docker/Dockerfile
task docker:run     # serves on http://localhost:8080
```

With compose (binds `127.0.0.1:8083`):

```sh
task docker:up      # docker compose -f docker/docker-compose.yml up -d --build
task docker:down
```

Tagged releases are published to the private registry `registry.adz.pm` (see below); with a registry user that
may read `adzpm/**`:

```sh
docker login registry.adz.pm
docker run --rm -p 8080:8080 registry.adz.pm/adzpm/pubg-map:0.3.4
```

## Helm

From the repo:

```sh
helm install pubg-map ./helm/pubg-map
kubectl port-forward svc/pubg-map 8080:80
```

Or from the OCI registry, which is private: `helm` and the cluster need a registry user that may read `adzpm/**`, the
cluster through `imagePullSecrets`:

```sh
helm registry login registry.adz.pm
kubectl create secret docker-registry registry-pull --docker-server=registry.adz.pm \
  --docker-username=... --docker-password=...
helm install pubg-map oci://registry.adz.pm/adzpm/charts/pubg-map --version 0.3.4 \
  --set 'imagePullSecrets[0].name=registry-pull'
```

The deployment is hardened by default: non-root, read-only root filesystem (the server writes nothing to disk),
dropped capabilities, seccomp `RuntimeDefault`, probes on `/healthz`. Values worth knowing:

| Value | Default | Purpose |
| --- | --- | --- |
| `image.repository` / `image.tag` | `registry.adz.pm/adzpm/pubg-map` / chart `appVersion` | Image to run |
| `ingress.enabled` / `ingress.hosts` | `false` / `pubg-map.local` | Expose the site through an Ingress |
| `resources` | `10m` cpu / `32Mi`–`128Mi` memory | Sized for a small static file server; no cpu limit on purpose |
| `autoscaling.enabled` | `false` | HPA between 1 and 3 replicas at 80% cpu |
| `preStopSleepSeconds` | `5` | A stopping pod keeps serving this long before `SIGTERM`, until traefik stops routing to it: no 502 in a rollout (Kubernetes' `sleep` preStop action, 1.30 and later; the image has no `sleep`) |

The full reference lives in [`helm/pubg-map/README.md`](../helm/pubg-map/README.md) and
[`values.yaml`](../helm/pubg-map/values.yaml); values are validated by `values.schema.json`.
