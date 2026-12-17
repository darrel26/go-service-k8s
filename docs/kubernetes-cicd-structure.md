# Kubernetes CI/CD Project Structure

This note analyzes a generic EKS-oriented project layout and adapts it to this
repository: the repo is `go-service-k8s`, the first deployed service is
`go-service-authorization`, and it runs on a local kind cluster with Helm, images
in GHCR, and ephemeral-kind validation in CI, with EKS as a later step.

## 1. Structure that was analyzed

The source sketch proposed a complete EKS deployment layout:

```
k8s-project/
├── .github/workflows/ci-cd.yml     # build + deploy pipeline
├── app/                            # application source
│   ├── src/main/java/              # Java source (or your app code)
│   ├── src/main/resources/application.properties
│   ├── Dockerfile
│   └── requirements.txt            # Python dependencies
├── k8s/
│   ├── namespace/namespace.yaml
│   ├── deployment/deployment.yaml
│   ├── service/service.yaml
│   ├── ingress/ingress.yaml        # ALB / NGINX
│   ├── config/configmap.yaml
│   ├── secret/secret.yaml
│   ├── hpa/hpa.yaml
│   ├── pv/pv.yaml                  # if required
│   └── pvc/pvc.yaml                # if required
├── terraform/
│   ├── modules/eks/                # EKS cluster provisioning
│   ├── modules/vpc/                # VPC + networking
│   ├── main.tf
│   ├── variables.tf
│   ├── outputs.tf
│   └── terraform.tfvars
├── scripts/
│   ├── deploy.sh
│   └── cleanup.sh
├── .gitignore
└── README.md
```

Proposed high-level flow:

```
Code Push -> GitHub Actions (build & push image) -> Terraform (provision EKS)
          -> kubectl apply (deploy app) -> Application (running on EKS)
```

## 2. What the sketch gets right

- Separates application code, Kubernetes manifests, infrastructure, and CI.
- Covers the full EKS lifecycle rather than only the app manifests.
- Uses Terraform modules for VPC and EKS, which is the correct decomposition.
- Includes HPA and treats PV/PVC as conditional rather than mandatory.
- Names every manifest kind a deployment typically needs.

## 3. Gaps and corrections

| Area | Problem in the sketch | Why it matters | Recommended |
| --- | --- | --- | --- |
| Manifest layout | One directory per manifest file | Clutter; does not work with Kustomize/Helm conventions | Flat `templates/` inside a Helm chart, or flat `base/` files |
| App layout | `app/` with Java/Python markers | Not this repo; wrapping breaks `cmd/`, `internal/`, `go.mod`, Docker context | Keep the Go app at repo root |
| Pipeline order | Terraform runs on every code push | Slow, stateful, risky in the app hot path | Split platform pipeline from app pipeline |
| Registry | Missing from the tree | No artifact source; EKS nodes need pull permission | GHCR now, ECR on EKS |
| Secrets | Committed `secret.yaml` | Base64 is not encryption | Sealed Secrets, SOPS, or External Secrets |
| Environment model | Single environment | No safe dev/prod promotion | `values-dev.yaml` / `values-prod.yaml` |
| Namespace ownership | Ambiguous | Helm and Terraform can fight over it | One owner: Helm `--create-namespace` or Terraform |
| Cluster add-ons | Not listed | Ingress and HPA need controllers | ingress-nginx + metrics-server; AWS LB Controller + IRSA on EKS |
| Terraform state | No backend, `tfvars` in git | State corruption and secret leakage | S3 + DynamoDB lock; ignore state; pin providers |
| Storage | PV/PVC included generically | The service is stateless | Omit PV/PVC |
| Delivery scripts | `deploy.sh` duplicates CI | Logic drifts between shell and CI | Makefile targets reused by CI |
| Pod hardening | Probes/resources/securityContext absent | Restarts, noisy neighbors, privilege risk | Probes, requests/limits, non-root |
| CI quality | Only build/push | Regressions merge unnoticed | fmt/vet/test/lint gates |
| EKS auth | Not addressed | Static keys are a long-lived risk | GitHub OIDC + IRSA |

## 4. Recommended structure for this repo

The app stays at the repo root because it is the module. Kubernetes becomes a
Helm chart; Terraform is limited to platform add-ons until EKS is adopted.

```
go-service-k8s/
├── cmd/server/                     # wiring only
├── internal/                       # business code
├── etc/conf.yaml                   # baked-in base config
├── Dockerfile
├── Makefile
├── k8s/                            # deployment source of truth (not the cluster)
│   ├── kind-config.yaml                # host 80/443 -> control plane
│   ├── go-service-authorization/   # first service chart; dir == chart name
│   │   ├── Chart.yaml
│   │   ├── values.yaml                 # defaults
│   │   ├── values-dev.yaml
│   │   ├── values-prod.yaml
│   │   ├── .helmignore
│   │   └── templates/
│   │       ├── _helpers.tpl
│   │       ├── deployment.yaml
│   │       ├── service.yaml
│   │       ├── ingress.yaml
│   │       ├── configmap.yaml
│   │       ├── secret.yaml
│   │       ├── hpa.yaml
│   │       └── NOTES.txt
│   └── go-service-billing/         # future service; not created yet
├── terraform/
│   ├── versions.tf                 # pinned providers + backend
│   ├── main.tf                     # add-on helm_release resources
│   ├── variables.tf
│   ├── outputs.tf
│   └── terraform.tfvars            # non-secret values only
├── .github/workflows/
│   ├── ci.yml                      # test + lint + ephemeral kind
│   ├── release.yml                 # image -> GHCR
│   └── terraform.yml               # platform only, gated
├── docs/
└── README.md
```

Notes:

- The namespace is created by `helm upgrade --install --create-namespace`, not by
  a manifest, so the chart does not own a cluster-scoped object.
- `deployment`, `service`, `ingress`, `configmap`, `secret`, and `hpa` are always
  needed for this service; PV/PVC are intentionally absent because it is
  stateless.
- `secret.yaml` renders only when values are supplied and should never carry
  committed plaintext.

### Layout vs runtime

`k8s/` is a Git directory, not an object in the cluster. The cluster has no
"k8s" parent; the folder is where desired state lives. The first service in this
repo is `go-service-authorization`.

```
REPO (desired state)                     CLUSTER (namespace app-dev)
k8s/go-service-authorization/
  templates/deployment.yaml  ──────────► Deployment go-service-authorization
                                           └── ReplicaSet ──► Pods
  templates/service.yaml     ──────────► Service go-service-authorization
                                           └── EndpointSlice ──► ready Pods
  templates/ingress.yaml     ──────────► Ingress go-service-authorization
  templates/configmap.yaml   ──────────► ConfigMap
  templates/secret.yaml      ──────────► Secret
  templates/hpa.yaml         ──────────► HPA --scaleTargetRef--> Deployment
```

HPA is a sibling of the Deployment, not its parent: it changes `spec.replicas`,
and the Deployment/ReplicaSet create the pods.

Naming contract for every service:

| Thing | First service | Future |
| --- | --- | --- |
| Repo folder | `k8s/go-service-authorization/` | `k8s/go-service-*` |
| Chart | `go-service-authorization` | `go-service-*` |
| Helm release | `go-service-authorization` | `go-service-*` |
| Deployment / Service | `go-service-authorization` | `go-service-*` |
| Image | `go-service-authorization:<sha>` | same rule |
| Ingress host | `go-service-authorization.local` | `go-service-*.local` |

Keep folder, chart, release, workload, and image names identical so `kubectl`,
`helm list`, and CI logs line up.

## 5. Folder responsibilities

| Path | Responsibility |
| --- | --- |
| `cmd/server/` | Process entry point; wires config, tracer, HTTP, grace |
| `internal/` | Business logic, handlers, lib |
| `k8s/` | Git folder of per-service charts; not the cluster |
| `k8s/go-service-authorization/` | First service chart; renders its workload |
| `k8s/kind-config.yaml` | Local cluster with ingress port mappings |
| `terraform/` | Platform add-ons now; VPC/EKS later |
| `.github/workflows/` | CI, image release, gated platform pipeline |
| `Makefile` | Local build/test/deploy/smoke loops reused by CI |

## 6. Corrected flow

```
Platform (rare, gated):
  Terraform -> VPC + EKS -> ingress controller + metrics-server -> kubeconfig

App (every push):
  fmt/vet/test -> build image -> GHCR tag (git SHA)
               -> ephemeral kind: helm install + smoke test
               -> (EKS) helm upgrade against the cluster
```

Terraform owns platform resources; Helm owns the application. One owner per
resource prevents state drift between `terraform apply` and `helm upgrade`.

## 7. kind now, EKS later

| Concern | kind (current) | EKS (later) |
| --- | --- | --- |
| Cluster | `kind create cluster` | Terraform `vpc` + `eks` modules |
| Registry | `kind load` locally; GHCR for artifacts | ECR |
| Ingress | ingress-nginx with host ports | AWS Load Balancer Controller (ALB) + IRSA |
| Metrics | metrics-server (patched for kind TLS) | metrics-server add-on |
| Storage | none | EBS CSI driver if stateful |
| Auth | none | GitHub OIDC; IRSA for pods |
| State | local, gitignored | S3 + DynamoDB lock |
| Deploy | Helm CLI; ephemeral kind in CI | Helm in CI with `aws eks update-kubeconfig` |

EKS-specific additions the sketch omitted:

- GitHub Actions assumes an IAM role via OIDC; no static access keys.
- The AWS Load Balancer Controller needs IRSA and subnet tags.
- Node/pod pull permission for ECR comes from the node role, or an
  `imagePullSecret` for cross-account pulls.
- HPA needs metrics-server installed; EKS does not ship it by default.

## 8. Deployment manifest checklist

Every `deployment.yaml` should set:

- `image` pinned to an immutable git SHA, not `:latest`.
- `containerPort: 8080`.
- `envFrom` ConfigMap and Secret rather than inline values.
- `livenessProbe` and `readinessProbe` as `httpGet` on `/healthz` — distroless
  has no shell, so `exec` probes are invalid.
- `resources.requests` and `resources.limits`; HPA depends on CPU requests.
- `securityContext`: `runAsNonRoot`, `allowPrivilegeEscalation: false`,
  `readOnlyRootFilesystem: true`.
- `terminationGracePeriodSeconds: 30`, above the app's 10s shutdown timeout.
- A `checksum/config` annotation so ConfigMap changes roll the pods.

`ingress.yaml` must set `ingressClassName: nginx`, a host, path prefix `/`, and
the Service backend port. The controller must be installed before it works.

## 9. CI/CD design

- `ci.yml` runs on pull requests and pushes: format check, vet, tests, Helm lint
  and template, then an ephemeral kind smoke test.
- `release.yml` runs on `main`: build and push a SHA-tagged image to GHCR with
  `packages: write`.
- `terraform.yml` runs only when `terraform/**` changes, behind a protected
  environment and approval.
- The ephemeral test builds the image, loads it with `kind load`, and installs
  with `image.pullPolicy=Never`, so CI needs no registry credentials.
- Pin actions to commit SHAs and keep `permissions` least-privilege.

## 10. Adoption checklist

1. Create kind cluster with ingress port mappings.
2. Install ingress-nginx and metrics-server; verify a dummy route.
3. Scaffold the chart and render it with `helm template`.
4. Deploy locally; confirm `/healthz` through the Ingress.
5. Add probes, resources, securityContext, and HPA.
6. Add `ci.yml` with ephemeral kind smoke test.
7. Add `release.yml` pushing to GHCR.
8. Move add-ons into Terraform, gated.
9. When adopting EKS: add VPC/EKS modules, OIDC, ECR, AWS LB Controller.

## Related notes

- [Kubernetes environment step-by-step learning guide](kubernetes-learning-guide.md)
- [Kubernetes architecture and kubectl operations](kubernetes-architecture-and-kubectl.md)
- [Adding a new service](adding-a-new-service.md)
- [Multi-stage Docker build](multi-stage-docker.md)
- [Graceful shutdown and port 8080](graceful-shutdown-port-8080.md)
- [Log fan-out](log-fanout.md)
