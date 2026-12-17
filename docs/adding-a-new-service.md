# Adding a New Service

This is the repeatable procedure for adding a second, third, or Nth service to
the same cluster. It assumes the platform from
[Kubernetes CI/CD Project Structure](kubernetes-cicd-structure.md) is already in
place: kind, ingress-nginx, metrics-server, a Helm chart pattern, and CI.

The rule: **new service, same contract.** Copy the chart, change the values, keep
the structure. Divergence makes every service a special case.

## 1. Choose the repo topology first

| Topology | Benefits | Costs |
| --- | --- | --- |
| One repo per service | Independent CI, versioning, ownership; clear blast radius | Shared code and chart updates are duplicated |
| Monorepo | Atomic changes, one toolchain, easy to compare services | CI needs path filters; larger blast radius; tooling complexity |

This repo keeps the app at the root. Adding a second app means either:

- **New repository** — copy the chart and workflow templates. Recommended for
  learning; no restructure of the existing app.
- **Monorepo restructure** — move to `services/<name>/` and chart to
  `k8s/<name>/`. This changes Docker build context and `COPY` paths, so do it
  deliberately, not as a side effect.

Pick one before adding the first service. Mixing both later is painful.

## 2. Namespace and naming

**Namespace options**

| Model | Use when |
| --- | --- |
| One namespace per environment (`app-dev`, `app-prod`) | Small setups; simple discovery |
| One namespace per service (`orders`, `payments`) | Isolation, quotas, RBAC per service |
| One namespace per team | Larger organizations |

For this learning cluster, start with one `app-dev` namespace for dev and add
`app-prod` later. Add `ResourceQuota` and `LimitRange` when more than one
service shares a namespace.

**Labels every workload should carry**

```yaml
app.kubernetes.io/name: orders
app.kubernetes.io/instance: orders-dev
app.kubernetes.io/version: "<git-sha>"
app.kubernetes.io/component: api
app.kubernetes.io/part-of: go-service-platform
app.kubernetes.io/managed-by: Helm
```

**DNS and host conventions**

- In-cluster: `http://orders.app-dev.svc.cluster.local`
- Ingress host: `orders.local` for kind, `orders.dev.example.com` later.
- One unique host per service; never reuse a host across charts.

## 3. Seed the chart

```bash
cp -r k8s/go-service-authorization k8s/go-service-orders
```

Change only:

1. `Chart.yaml` → `name: go-service-orders`.
2. `values.yaml` → `image.repository`, `ingress.host`, `service` ports if needed.
3. `values-dev.yaml` / `values-prod.yaml` → hosts, replicas, resources.
4. `templates/tests/` → the probe path if the new app differs.

Keep the standard keys (`image`, `replicaCount`, `service`, `ingress`, `config`,
`secret`, `resources`, `probes`, `autoscaling`). Do not rename them per service.

Helm derives object names from `.Chart.Name` through `_helpers.tpl`, so a copy
usually needs no template edits. If you set `fullnameOverride` or hardcode a
name in a template, update it.

Avoid a shared library chart until you have 3+ services; see
[Scaling the pattern](#12-scaling-the-pattern).

## 4. Values contract

```yaml
image:
  repository: ghcr.io/darrel26/go-service-orders
  tag: ""
  pullPolicy: IfNotPresent
replicaCount: 2
service:
  port: 80
  targetPort: 8080
ingress:
  enabled: true
  className: nginx
  host: orders.local
config:
  SERVER_HTTP_ADDRESS: "0.0.0.0"
  SERVER_HTTP_PORT: "8080"
  SERVER_LOG_LEVEL: "info"
secret: {}
resources:
  requests: { cpu: 50m, memory: 64Mi }
  limits:   { cpu: 500m, memory: 128Mi }
probes:
  livenessPath: /healthz
  readinessPath: /healthz
autoscaling:
  enabled: false
  minReplicas: 2
  maxReplicas: 5
  targetCPUUtilizationPercentage: 70
```

## 5. Routing

| Need | Pattern | Notes |
| --- | --- | --- |
| Public HTTP API | Unique host → Service | Simplest and safest |
| Many services, one host | Path prefix → Service | Requires the app to serve under the prefix or a rewrite annotation; brittle |
| Internal-only service | `ClusterIP`, no Ingress | Callers use `svc.namespace.svc.cluster.local` |
| gRPC | Ingress with `backend-protocol: GRPC` | Needs HTTP/2 and separate annotations; consider a dedicated ingress class |
| WebSockets | ingress-nginx defaults | Raise `proxy-read-timeout` for long-lived connections |
| Background worker | No Service, no Ingress | Deployment or CronJob only |

Do not put two charts behind the same host and path; routing becomes
nondeterministic.

## 6. Ports and containers

- Standardize the container port at `8080` for Go services; Service `port: 80`,
  `targetPort: 8080`.
- One app process per pod. If a sidecar is added, give it a distinct port.
- Never hardcode the public port in the app; read it from config.

## 7. Dependencies

- **Do not bundle a database in the app chart.** Use a managed service or a
  separate Helm release (for example a Bitnami chart with a PVC).
- Put the host in a ConfigMap and credentials in a Secret.
- Run migrations as a `Job` or an `initContainer`, never on every replica start.
- Do not make liveness depend on the database; a database blip should not restart
  every pod. Reflect dependency health in readiness or a separate check.

## 8. CI/CD for the new service

- Give the image a unique name: `ghcr.io/<owner>/<new-service>`.
- Use an immutable tag (git SHA).
- In a monorepo, filter by path so only the affected service deploys:

```yaml
on:
  push:
    branches: [main]
    paths:
      - "services/orders/**"
      - "k8s/go-service-orders/**"
      - ".github/workflows/orders.yml"
```

- Use a per-service `concurrency` group so two deploys of the same service do not
  overlap.
- Run the same gates: fmt/vet/test, `helm lint`, `helm template`, ephemeral-kind
  smoke.
- Deploy only that release: `helm upgrade --install orders ...`.
- Require an environment approval before prod.

## 9. Observability

- Set `OTEL_SERVICE_NAME` to the service name.
- Set
  `OTEL_RESOURCE_ATTRIBUTES=service.version=<sha>,deployment.environment.name=dev`.
- Log JSON to stderr; never log secrets.
- Use the service name consistently in traces, metrics, and dashboards.

## 10. Security baseline

Every new service reuses the platform baseline:

- `runAsNonRoot`, `allowPrivilegeEscalation: false`, drop all capabilities.
- `readOnlyRootFilesystem: true` (mount `emptyDir` for writable paths).
- `automountServiceAccountToken: false` unless the pod calls the Kubernetes API.
- Secrets from Sealed Secrets, External Secrets, or SOPS — never values in git.
- Add a default-deny `NetworkPolicy` when services stop being trusted by default.
- Scan the image in CI.

## 11. Worked example: adding `go-service-orders`

```bash
cp -r k8s/go-service-authorization k8s/go-service-orders
# edit Chart.yaml, values.yaml, values-dev.yaml

helm lint k8s/go-service-orders
helm template orders k8s/go-service-orders -f k8s/go-service-orders/values-dev.yaml

helm upgrade --install orders k8s/go-service-orders \
  -n app-dev --create-namespace \
  -f k8s/go-service-orders/values-dev.yaml \
  --set image.repository=go-service-orders \
  --set image.tag=dev \
  --atomic --wait --timeout 5m

kubectl rollout status deployment/orders -n app-dev
curl -s -H "Host: orders.local" http://localhost/healthz
```

Add `127.0.0.1 orders.local` to `/etc/hosts` if you want to use
the hostname directly. If you remapped kind host ports in the learning guide,
use `:8081` in the URL.

## 12. Scaling the pattern

| Service count | Approach |
| --- | --- |
| 1–3 | Copy the chart per service; keep the values contract identical |
| 4+ | Extract a Helm library chart for shared templates, or a service-template repo |
| Many | Reusable GitHub Actions workflows + a shared chart + per-service values |

Extract only when duplication becomes painful. A premature shared chart is
harder to change than two copies.

## 13. Anti-patterns

- Forking manifests per service until they drift.
- Deploying into `default` with no labels.
- Reusing an Ingress host or path across charts.
- `:latest` tags.
- A database inside the app chart.
- Secrets committed in `values.yaml`.
- One monolithic workflow with no path filters in a monorepo.
- Running migrations on every replica.
- No resource requests, so HPA cannot scale.
- Making liveness depend on external services.

## 14. Definition of done

- [ ] Unique chart, image, and Ingress host.
- [ ] Same values contract as existing services.
- [ ] Probes, resources, and security context set.
- [ ] Secret handling chosen before the first deploy.
- [ ] `helm lint` and `helm template` pass.
- [ ] CI validates the chart in an ephemeral kind cluster.
- [ ] `kubectl rollout status` succeeds.
- [ ] `/healthz` reachable through the Ingress.
- [ ] Logs, traces, and metrics carry the service name.
- [ ] Docs updated: this file, the README, and the architecture note.

## References

- Namespaces: https://kubernetes.io/docs/concepts/overview/working-with-objects/namespaces/
- ResourceQuota: https://kubernetes.io/docs/concepts/policy/resource-quotas/
- LimitRange: https://kubernetes.io/docs/concepts/policy/limit-range/
- NetworkPolicy: https://kubernetes.io/docs/concepts/services-networking/network-policies/
- DNS for services: https://kubernetes.io/docs/concepts/services-networking/dns-pod-service/
- Ingress path types: https://kubernetes.io/docs/concepts/services-networking/ingress/#path-types
- gRPC on ingress-nginx: https://kubernetes.github.io/ingress-nginx/examples/grpc/
- StatefulSet: https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/
- Job: https://kubernetes.io/docs/concepts/workloads/controllers/job/
- CronJob: https://kubernetes.io/docs/concepts/workloads/controllers/cron-jobs/
- Helm library charts: https://helm.sh/docs/topics/library_charts/
- Helm subcharts: https://helm.sh/docs/chart_template_guide/subcharts_and_globals/
- OTel environment variables: https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/
- GitHub Actions path filters: https://docs.github.com/en/actions/using-workflows/workflow-syntax-for-github-actions#onpushpull_requestpull_request_targetpathspaths-ignore
- Bitnami charts (dependencies): https://github.com/bitnami/charts

## Related notes

- [Kubernetes CI/CD Project Structure](kubernetes-cicd-structure.md)
- [Kubernetes environment step-by-step learning guide](kubernetes-learning-guide.md)
- [Kubernetes architecture and kubectl operations](kubernetes-architecture-and-kubectl.md)
- [Multi-stage Docker build](multi-stage-docker.md)
- [Graceful shutdown and port 8080](graceful-shutdown-port-8080.md)
