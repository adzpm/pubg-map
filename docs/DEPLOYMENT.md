# Deployment

The production image is a two-stage build: `node:26.15.0-alpine` builds the bundle,
`nginxinc/nginx-unprivileged:1.31.7-alpine` serves it as uid 101 on port 8080, with the full tile tree baked in and a
`GET /healthz` endpoint answering `ok`.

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

The deployment is hardened by default: non-root, read-only root filesystem, dropped capabilities, seccomp
`RuntimeDefault`, probes on `/healthz`. Values worth knowing:

| Value | Default | Purpose |
| --- | --- | --- |
| `image.repository` / `image.tag` | `registry.adz.pm/adzpm/pubg-map` / chart `appVersion` | Image to run |
| `ingress.enabled` / `ingress.hosts` | `false` / `pubg-map.local` | Expose the site through an Ingress |
| `resources` | `10m` cpu / `32Mi`–`128Mi` memory | Sized for nginx serving static files; no cpu limit on purpose |
| `autoscaling.enabled` | `false` | HPA between 1 and 3 replicas at 80% cpu |

The full reference lives in [`helm/pubg-map/README.md`](../helm/pubg-map/README.md) and
[`values.yaml`](../helm/pubg-map/values.yaml); values are validated by `values.schema.json`.
