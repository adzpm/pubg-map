# pubg-map

Helm chart for [pubg-map](https://github.com/adzpm/pubg-map) — interactive PUBG maps,
a static Vue 3 + Leaflet SPA (with its full webp tile pyramid baked into the image)
served on port 8080 by a small Go static file server in a distroless image.

The deployment is hardened by default: non-root (uid 65532, the image's `nonroot`
user), read-only root filesystem (the server writes nothing to disk), no capabilities,
seccomp `RuntimeDefault`, and liveness/readiness probes against `/healthz`: readiness
on the site's port 8080, liveness on port 8081, which answers only `/healthz`, is
outside the connection cap and is not in the Service.

## Quickstart

```sh
helm install pubg-map ./helm/pubg-map
kubectl port-forward svc/pubg-map 8080:80
# open http://127.0.0.1:8080
```

With an ingress:

```sh
helm install pubg-map ./helm/pubg-map \
  --set ingress.enabled=true \
  --set ingress.className=nginx \
  --set 'ingress.hosts[0].host=pubg-map.example.com' \
  --set 'ingress.hosts[0].paths[0].path=/' \
  --set 'ingress.hosts[0].paths[0].pathType=Prefix'
```

## Important values

| Key | Default | Description |
| --- | --- | --- |
| `replicaCount` | `1` | Replicas; ignored when autoscaling is enabled |
| `image.repository` | `registry.adz.pm/adzpm/pubg-map` | Image repository (private: set `imagePullSecrets`) |
| `image.tag` | `""` | Image tag; defaults to the chart `appVersion` |
| `service.type` | `ClusterIP` | Service type |
| `service.port` | `80` | Service port (container listens on 8080) |
| `ingress.enabled` | `false` | Expose via Ingress |
| `ingress.hosts` | `pubg-map.local` | Ingress host rules |
| `resources` | `10m/32Mi` req, `128Mi` limit | No cpu limit on purpose (avoids throttling) |
| `goMemLimit` | `100MiB` | `GOMEMLIMIT` of the server; keep it below the memory limit |
| `maxConns` | `256` | Connections served at once (`MAX_CONNS`, `0`: no cap); raise it with the memory limit, keep it above traefik replicas × 200 idle connections |
| `preStopSleepSeconds` | `5` | The old pod keeps serving this long before SIGTERM, while traefik stops routing to it (no 502 during a rollout; `0`: none) |
| `terminationGracePeriodSeconds` | `20` | At least `preStopSleepSeconds` + 10 (the server's shutdown grace) |
| `probes.liveness` | `/healthz` on port `health` (8081) | Outside the connection cap: a full cap fails readiness only, not liveness |
| `autoscaling.enabled` | `false` | HPA (1–3 replicas at 80% cpu) |
| `podDisruptionBudget.enabled` | `false` | PDB with `minAvailable: 1` |

See `values.yaml` for the full documented surface; values are validated by
`values.schema.json`.
