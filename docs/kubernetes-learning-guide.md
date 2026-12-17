# Kubernetes Environment — Step-by-Step Learning Guide

This is the hands-on companion to
[Kubernetes CI/CD Project Structure](kubernetes-cicd-structure.md). Each step has
the same shape:

- **Learn** — the concept behind the step.
- **Do** — commands to run.
- **Verify** — how you know it worked.
- **Read** — canonical references.

The guide targets a local kind cluster with Helm now and EKS later. It ends with
a reusable checklist for onboarding future services.

> The goal is that you type the manifests yourself. Copy-paste the commands, but
> write the YAML by hand so the field meanings stick.

## Project naming

Use these names consistently across the repo, chart, cluster, and CI:

| Thing | Value |
| --- | --- |
| Cluster | `go-service-k8s` |
| Namespace (dev) | `app-dev` |
| First service / chart / release | `go-service-authorization` |
| Image | `go-service-authorization:<tag>` |
| Ingress host | `go-service-authorization.local` |
| Future services | `go-service-*`, one chart each under `k8s/` |

`k8s/` is a repo folder that holds desired state; it is not the control plane
and not a parent object in the cluster. The cluster hierarchy is Namespace →
Deployment → ReplicaSet → Pod; HPA is a sibling that scales the Deployment. See
[layout vs runtime](kubernetes-cicd-structure.md#layout-vs-runtime).

## 0. Toolchain

| Tool | Used for | Install reference |
| --- | --- | --- |
| Docker | kind runs nodes as containers; image builds | https://docs.docker.com/engine/install/ |
| kind | local Kubernetes cluster | https://kind.sigs.k8s.io/docs/user/quick-start/ |
| kubectl | cluster API client | https://kubernetes.io/docs/tasks/tools/ |
| Helm | package and deploy the chart | https://helm.sh/docs/intro/install/ |
| Terraform | platform add-ons, later EKS | https://developer.hashicorp.com/terraform/install |
| Git | version control | https://git-scm.com/downloads |

Optional but useful:

| Tool | Used for | Reference |
| --- | --- | --- |
| kubeconform | schema-validate rendered manifests | https://github.com/yannh/kubeconform |
| actionlint | lint GitHub Actions YAML | https://github.com/rhysd/actionlint |
| Trivy | image vulnerability scan | https://trivy.dev/ |
| hey / k6 | load generation for HPA tests | https://github.com/rakyll/hey |

**Do**

```bash
kind version
kubectl version --client
helm version
terraform version
docker version
```

**Verify** — every command prints a version without errors.

## 1. Create the kind cluster

**Learn** — kind runs Kubernetes nodes as Docker containers. `extraPortMappings`
bridges host ports 80/443 into the control-plane node so the ingress controller
can receive traffic from your machine.

**Do** — write `k8s/kind-config.yaml`:

```yaml
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 80
        hostPort: 80
        protocol: TCP
      - containerPort: 443
        hostPort: 443
        protocol: TCP
```

```bash
kind create cluster --name go-service-k8s --config k8s/kind-config.yaml
kubectl cluster-info --context kind-go-service-k8s
kubectl get nodes -o wide
```

**Verify**

```bash
kubectl config current-context        # kind-go-service-k8s
kubectl get nodes                     # one control-plane node, Ready
```

**Gotcha — host port 80 is in use.** Identify the listener before retrying:

```bash
sudo ss -ltnp 'sport = :80'
docker ps --format '{{.Names}} {{.Ports}}'
```

Then pick one:

- **Free the port** if the listener is unused, for example
  `sudo systemctl stop apache2`.
- **Remap** the ingress ports (least destructive): set `hostPort: 8081` and
  `hostPort: 8443` in `kind-config.yaml`, then use `http://localhost:8081` with
  the `Host` header in later steps.

A failed `kind create` leaves no cluster. Run
`kind delete cluster --name go-service-k8s` before retrying.

**Read**

- kind quick start: https://kind.sigs.k8s.io/docs/user/quick-start/
- kind configuration: https://kind.sigs.k8s.io/docs/user/configuration/

## 2. Install an ingress controller

**Learn** — an Ingress object is only rules. The controller is the proxy that
watches those rules and programs itself. kind has no built-in controller, so
install ingress-nginx with host ports enabled.

**Do**

```bash
kubectl apply -f https://raw.githubusercontent.com/kubernetes/ingress-nginx/main/deploy/static/provider/kind/deploy.yaml
kubectl wait -n ingress-nginx --for=condition=ready pod \
  -l app.kubernetes.io/component=controller --timeout=180s
kubectl get ingressclass
```

**Verify** — `kubectl get ingressclass` shows `nginx`.

**Exercise** — read the controller Deployment and find the `hostPort` entries,
then compare them with the kind port mappings from step 1:

```bash
kubectl -n ingress-nginx get deploy ingress-nginx-controller \
  -o jsonpath='{range .spec.template.spec.containers[0].ports[*]}{.name}{" container="}{.containerPort}{" host="}{.hostPort}{"\n"}{end}'
```

Expected:

```text
http container=80 host=80
https container=443 host=443
webhook container=8443 host=
```

Only `80` and `443` have a `hostPort`; `8443` is the admission webhook and stays
cluster-internal. The controller pod runs on the kind node, so its `hostPort`
binds the node's port inside the node container. The chain is:

```text
host :80 -> kind extraPortMappings containerPort:80 -> node :80
         -> controller hostPort:80 -> ingress-nginx pod :80
```

`k8s/kind-config.yaml` maps `hostPort 80 -> containerPort 80` and
`hostPort 443 -> containerPort 443`, so the controller values match. Confirm the
published node ports:

```bash
docker ps --filter name=go-service-k8s-control-plane --format '{{.Ports}}'
# 0.0.0.0:80->80/tcp, 0.0.0.0:443->443/tcp, ...
```

**Read**

- Ingress concept: https://kubernetes.io/docs/concepts/services-networking/ingress/
- Ingress controllers: https://kubernetes.io/docs/concepts/services-networking/ingress-controllers/
- ingress-nginx deployment: https://kubernetes.github.io/ingress-nginx/deploy/
- kind + ingress-nginx: https://kind.sigs.k8s.io/docs/user/ingress/

## 3. Install metrics-server

**Learn** — Horizontal Pod Autoscaler reads usage from the metrics API, which
metrics-server provides. kind's kubelet uses self-signed certificates, so
metrics-server needs `--kubelet-insecure-tls` locally.

**Do**

```bash
kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/latest/download/components.yaml
kubectl patch deployment metrics-server -n kube-system --type=json \
  -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
kubectl rollout status deployment/metrics-server -n kube-system
kubectl get apiservice v1beta1.metrics.k8s.io
kubectl top nodes
```

**Verify** — the APIService reports `Available: True`, and `kubectl top nodes`
returns CPU/memory after a minute.

<!--
bash$ kubectl get apiservice v1beta1.metrics.k8s.io

NAME                     SERVICE                      AVAILABLE   AGE
v1beta1.metrics.k8s.io   kube-system/metrics-server   True        15h
-->

**Read**

- metrics-server: https://github.com/kubernetes-sigs/metrics-server
- metrics-server FAQ (kind TLS): https://github.com/kubernetes-sigs/metrics-server/blob/master/FAQ.md
- Metrics pipeline: https://kubernetes.io/docs/tasks/debug/debug-cluster/resource-metrics-pipeline/

## 4. Deploy the primitives by hand

**Learn** — before Helm hides the details, deploy one Namespace, ConfigMap,
Deployment, and Service yourself. Helm renders the same objects later, so this
exercise is the foundation of the chart. Labels and selectors are the glue: the
Deployment's `selector` must match the pod template labels, and the Service
selects the same labels.

| Hand-written file | Becomes this Helm template |
| --- | --- |
| `configmap.yaml` | `templates/configmap.yaml` |
| `deployment.yaml` | `templates/deployment.yaml` |
| `service.yaml` | `templates/service.yaml` |

**Prerequisite — the image must exist inside the kind node.** The cluster pulls
from its own containerd, not from your Docker daemon:

```bash
docker build -t go-service-authorization:dev .
kind load docker-image go-service-authorization:dev --name go-service-k8s
docker exec go-service-k8s-control-plane crictl images | grep go-service-authorization
```

**Do** — write the manifests in a scratch directory and apply them in dependency
order (ConfigMap before Deployment; Service once the pod labels exist):

```bash
export NS=app-dev          # dev namespace; keep it consistent with your values files
kubectl create namespace "$NS"

# Author k8s/manifests/{configmap,deployment,service}.yaml, then:
kubectl apply -n "$NS" -f k8s/manifests/
kubectl get all -n "$NS"
kubectl get endpoints -n "$NS"
```

Reference shape (type your own; this is the contract, not a copy-paste):

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: go-service-authorization-config
data:
  SERVER_HTTP_ADDRESS: "0.0.0.0"
  SERVER_HTTP_PORT: "8080"
  SERVER_LOG_LEVEL: "info"
```

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: go-service-authorization
spec:
  replicas: 2
  selector:
    matchLabels:
      app.kubernetes.io/name: go-service-authorization
  template:
    metadata:
      labels:
        app.kubernetes.io/name: go-service-authorization
    spec:
      terminationGracePeriodSeconds: 30
      containers:
        - name: server
          image: go-service-authorization:dev
          imagePullPolicy: IfNotPresent
          ports:
            - containerPort: 8080
          envFrom:
            - configMapRef:
                name: go-service-authorization-config
          readinessProbe:
            httpGet:
              path: /healthz
              port: 8080
          livenessProbe:
            httpGet:
              path: /healthz
              port: 8080
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 500m
              memory: 128Mi
```

```yaml
apiVersion: v1
kind: Service
metadata:
  name: go-service-authorization
spec:
  type: ClusterIP
  selector:
    app.kubernetes.io/name: go-service-authorization
  ports:
    - port: 80
      targetPort: 8080
```

**Verify**

```bash
kubectl get pods -n "$NS" -w
kubectl describe pod -n "$NS" -l app.kubernetes.io/name=go-service-authorization
kubectl get endpointslices -n "$NS"
kubectl port-forward -n "$NS" svc/go-service-authorization 8080:80
curl -s localhost:8080/healthz
```

- `Running` with `READY 1/1` means the readiness probe passed.
- A non-empty `ADDRESSES` column on the EndpointSlice means the selector matches
  ready pods.
- `curl` returns the JSON health envelope.
- `port-forward` tunnels to a pod through the Service; it does not exercise the
  Ingress (that is step 7).

`imagePullPolicy: IfNotPresent` works because the image was loaded into the kind
node. Without the `kind load` step the pod fails with `ImagePullBackOff`.

Add the `securityContext` from step 5 once the basic pod is healthy. Required
fields are summarized in
[the structure note](kubernetes-cicd-structure.md#8-deployment-manifest-checklist):
`containerPort: 8080`, `envFrom`, `httpGet` probes, resources, security context,
and `terminationGracePeriodSeconds: 30`.

**Clean up** so the chart owns these objects later:

```bash
kubectl delete -n "$NS" -f k8s/manifests/
```

**Read**

- Namespaces: https://kubernetes.io/docs/concepts/overview/working-with-objects/namespaces/
- Deployment: https://kubernetes.io/docs/concepts/workloads/controllers/deployment/
- Service: https://kubernetes.io/docs/concepts/services-networking/service/
- ConfigMap: https://kubernetes.io/docs/concepts/configuration/configmap/
- kubectl reference: https://kubernetes.io/docs/reference/kubectl/
- Architecture and object ownership: [Kubernetes architecture and kubectl operations](kubernetes-architecture-and-kubectl.md)

## 5. Probes, resources, and security context

**Learn**

- **Liveness** restarts a stuck container.
- **Readiness** removes a pod from Service endpoints until it can serve traffic.
- **Startup** protects slow starts from liveness restarts.
- The runtime image is distroless, so probes must be `httpGet`, never `exec: sh`.
- `resources.requests` drive scheduling and HPA targets; `limits` cap usage.
- `securityContext` should enforce non-root; the distroless `nonroot` user is
  UID 65532.

**Do** — add these to the Deployment and re-apply:

```yaml
securityContext:
  runAsNonRoot: true
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
```

Then observe:

```bash
kubectl get pod -n app-dev -o wide
kubectl describe pod -n app-dev -l app.kubernetes.io/name=go-service-authorization
kubectl get events -n app-dev --sort-by=.lastTimestamp
```

**Exercise** — break the readiness path, apply, and watch
`kubectl get endpoints -n app-dev` empty; revert. Then delete a pod and confirm the
logs show the graceful shutdown path.

**Note** — if the app ever writes to disk, mount an `emptyDir` at that path,
because `readOnlyRootFilesystem: true` blocks writes otherwise.

**Read**

- Probes: https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes/
- Resource requests and limits: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/
- Security context: https://kubernetes.io/docs/tasks/configure-pod-container/security-context/
- Pod Security Standards: https://kubernetes.io/docs/concepts/security/pod-security-standards/

## 6. Configuration and secrets

**Learn** — ConfigMaps hold non-sensitive settings; Secrets hold sensitive data
but are only base64-encoded, not encrypted. This app already reads
`etc/conf.yaml` from the image and overrides it with env vars via viper, so a
ConfigMap using `SERVER_*` keys works without rebuilding the image.

**Do** — create a ConfigMap for `SERVER_HTTP_ADDRESS`, `SERVER_HTTP_PORT`, and
`SERVER_LOG_LEVEL`, reference it with `envFrom`, and re-apply.

For secrets, choose one and never commit plaintext:

- Sealed Secrets: https://github.com/bitnami-labs/sealed-secrets
- External Secrets: https://external-secrets.io/
- SOPS: https://github.com/getsops/sops

**Verify** — change the log level in the ConfigMap, re-apply, and confirm the
pods roll (the `checksum/config` annotation from step 9) and emit the new level.
Distroless has no shell, so use `kubectl debug` rather than `kubectl exec -it`.

**Read**

- Secret concept: https://kubernetes.io/docs/concepts/configuration/secret/
- Good practices for secrets: https://kubernetes.io/docs/concepts/security/secrets-good-practices/
- kubectl debug: https://kubernetes.io/docs/tasks/debug/debug-application/debug-running-pod/

## 7. Expose it through Ingress

**Learn** — the Ingress maps a host and path to a Service port. With
ingress-nginx on kind, host port 80 reaches the controller, which routes by the
`Host` header.

**Do** — write `ingress.yaml`, add the host locally, and apply:

```bash
echo "127.0.0.1 go-service-authorization.local" | sudo tee -a /etc/hosts
kubectl apply -n app-dev -f k8s/manifests/ingress.yaml
kubectl get ingress -n app-dev
# port 80 by default; use :8081 if you remapped host ports in step 1
curl -s -H "Host: go-service-authorization.local" http://localhost/healthz
```

**Verify** — HTTP 200 with the health envelope. An empty `ADDRESS` column is
normal on kind; the port mapping is what matters. With a remapped port, use
`http://localhost:8081/healthz` or `http://go-service-authorization.local:8081/healthz`.

**Gotchas**

- `502` usually means the Service `port`/`targetPort` is wrong or no pod is ready.
- No routing at all usually means the controller is not ready or has no
  `ingressClassName`.

**Read**

- Ingress: https://kubernetes.io/docs/concepts/services-networking/ingress/
- ingress-nginx user guide: https://kubernetes.github.io/ingress-nginx/user-guide/nginx-configuration/
- cert-manager (TLS later): https://cert-manager.io/docs/

## 8. Add the Horizontal Pod Autoscaler

**Learn** — `autoscaling/v2` scales on CPU utilization relative to
`resources.requests.cpu`. HPA owns the replica count, so the Deployment should
not also set `replicas` when autoscaling is on.

**Do** — set a CPU request, apply the HPA, watch it, and generate load:

```bash
kubectl get hpa -n app-dev -w
kubectl run -it --rm load --image=busybox:1.36 --restart=Never -- \
  sh -c 'while true; do wget -q -O- http://go-service-authorization.app-dev.svc.cluster.local/healthz; done'
```

**Verify** — `TARGETS` shows a percentage and `REPLICAS` rises above the
minimum. Delete the load pod and watch it scale back down.

**Read**

- HPA task: https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale/
- HPA walkthrough: https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale-walkthrough/

## 9. Package everything as a Helm chart

**Learn** — a chart templates the manifests, values parameterize environments,
and a release gives you history and rollback. `--atomic` rolls back a failed
install; `--wait` blocks until resources are ready.

**Do**

```bash
helm create k8s/go-service-authorization
# Replace the sample templates with your manifests, then:
helm lint k8s/go-service-authorization
helm template go-service-authorization k8s/go-service-authorization \
  -f k8s/go-service-authorization/values-dev.yaml
helm upgrade --install go-service-authorization k8s/go-service-authorization \
  -n app-dev --create-namespace \
  -f k8s/go-service-authorization/values-dev.yaml \
  --atomic --wait --timeout 5m
helm history go-service-authorization -n app-dev
helm rollback go-service-authorization 1 -n app-dev
```

**Note** — `helm create` scaffolds a starter chart, including sample templates.
If `k8s/go-service-authorization/` already exists with empty placeholder files,
either remove them first or add `Chart.yaml`, `values.yaml`, `_helpers.tpl`, and
`.helmignore` by hand. It does not create `values-dev.yaml`/`values-prod.yaml`;
add those yourself, then replace the sample templates with your manifests.

Two patterns worth adding:

```gotemplate
{{- if not .Values.autoscaling.enabled }}
replicas: {{ .Values.replicaCount }}
{{- end }}
```

```gotemplate
annotations:
  checksum/config: {{ include (print $.Template.BasePath "/configmap.yaml") . | sha256sum }}
```

**Verify** — `helm lint` passes, `helm template` renders valid YAML, the release
deploys, and `helm rollback` restores a previous revision. Optionally add
`templates/tests/` and run `helm test`.

**Read**

- Helm quickstart: https://helm.sh/docs/intro/quickstart/
- Chart template guide: https://helm.sh/docs/chart_template_guide/
- Values files: https://helm.sh/docs/chart_template_guide/values_files/
- Best practices: https://helm.sh/docs/chart_best_practices/
- Chart tests: https://helm.sh/docs/topics/chart_tests/

## 10. Automate the local loop

**Learn** — a Makefile makes the local workflow repeatable and lets CI reuse the
same commands.

**Do** — add targets such as `cluster-up`, `cluster-down`, `deploy`, and
`smoke`, then run `make deploy && make smoke`.

**Read**

- GNU Make manual: https://www.gnu.org/software/make/manual/make.html

## 11. Validate on every pull request

**Learn** — GitHub-hosted runners cannot reach your local kind cluster. Use an
ephemeral kind cluster inside the job to prove the chart installs and serves
traffic. Load the locally built image with `kind load` and set
`image.pullPolicy=Never`, so the job needs no registry credentials.

**Do** — build `ci.yml` with jobs for `test` (fmt/vet/test), `chart` (lint and
template), and `integration` (ephemeral kind). See the workflow skeleton in
[the structure note](kubernetes-cicd-structure.md#9-cicd-design).

Add manifest and workflow linting:

```bash
helm template go-service-authorization k8s/go-service-authorization -f k8s/go-service-authorization/values-dev.yaml \
  | kubeconform -strict -summary
actionlint
```

**Verify** — the pull request gets green `test`, `chart`, and `integration`
checks, and the smoke step returns `/healthz`.

**Read**

- GitHub Actions: https://docs.github.com/en/actions
- helm/kind-action: https://github.com/helm/kind-action
- kubeconform: https://github.com/yannh/kubeconform
- actionlint: https://github.com/rhysd/actionlint

## 12. Release the image to GHCR

**Learn** — CI builds and pushes an immutable image tagged with the commit SHA.
GHCR uses `GITHUB_TOKEN` with `packages: write`, so no extra secret is stored.
BuildKit caching keeps rebuilds fast.

**Do** — create `release.yml` that logs in to `ghcr.io`, builds with
`docker/build-push-action`, and tags `ghcr.io/<owner>/go-service-authorization:<sha>`.

**Verify** — the package appears under the repository's Packages, and
`docker pull ghcr.io/<owner>/go-service-authorization:<sha>` succeeds.

**Optional** — add a Trivy scan, SBOM, and provenance attestation.

**Read**

- Container registry: https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry
- build-push-action: https://github.com/docker/build-push-action
- Docker Build: https://docs.docker.com/build/
- Trivy: https://trivy.dev/

## 13. Move platform add-ons into Terraform

**Learn** — Terraform owns long-lived platform resources; Helm owns the
application. Giving each resource a single owner prevents drift. Terraform
tracks state, so it must not be applied from two places at once.

**Do** — pin providers, configure the Helm provider against the kind
kubeconfig, and declare `helm_release` resources for ingress-nginx and
metrics-server. Then stop installing them by hand.

```bash
cd terraform
terraform init
terraform plan
terraform apply
terraform state list
```

**Verify** — `terraform state list` shows the add-on releases, and
`kubectl get pods -n ingress-nginx` is still healthy.

Rules:

- Do not also `helm install` the same add-ons manually.
- Ignore `*.tfstate` and `.terraform/`; commit `.terraform.lock.hcl`.
- Add a remote backend (S3 + DynamoDB) before sharing or using CI.

**Read**

- Terraform docs: https://developer.hashicorp.com/terraform/docs
- Helm provider: https://registry.terraform.io/providers/hashicorp/helm/latest/docs
- S3 backend: https://developer.hashicorp.com/terraform/language/backend/s3
- Provider version pinning: https://developer.hashicorp.com/terraform/language/providers/requirements

## 14. Future: move to EKS

**Learn** — EKS adds managed control plane, VPC networking, IAM, and cloud load
balancers. The workload chart does not change; the platform and auth layers do.

**Do** — plan the migration in this order:

1. Provision VPC and EKS with the community modules.
2. Push images to ECR instead of GHCR.
3. Authenticate GitHub Actions with OIDC, not static keys.
4. Update kubeconfig with `aws eks update-kubeconfig`.
5. Install the AWS Load Balancer Controller with IRSA for ALB ingress.
6. Install metrics-server; add the EBS CSI driver if storage is needed.
7. Move Terraform state to S3 with DynamoDB locking.

```bash
aws eks update-kubeconfig --name <cluster> --region <region>
terraform plan
```

**Verify** — `kubectl get nodes` shows EKS nodes, the ALB provisions for the
Ingress, and HPA reports metrics.

**Note** — EKS bills hourly. Run `terraform plan` first and destroy when done.

**Read**

- EKS user guide: https://docs.aws.amazon.com/eks/latest/userguide/
- VPC module: https://registry.terraform.io/modules/terraform-aws-modules/vpc/aws/latest
- EKS module: https://registry.terraform.io/modules/terraform-aws-modules/eks/aws/latest
- ECR: https://docs.aws.amazon.com/AmazonECR/latest/userguide/what-is-ecr.html
- kubeconfig: https://docs.aws.amazon.com/eks/latest/userguide/create-kubeconfig.html
- GitHub OIDC to AWS: https://docs.github.com/en/actions/deployment/security-hardening-your-deployments/configuring-openid-connect-in-amazon-web-services
- IRSA: https://docs.aws.amazon.com/eks/latest/userguide/iam-roles-for-service-accounts.html
- AWS Load Balancer Controller: https://kubernetes-sigs.github.io/aws-load-balancer-controller/latest/
- EBS CSI driver: https://docs.aws.amazon.com/eks/latest/userguide/ebs-csi.html

## 15. Optional: GitOps

**Learn** — push-based CD runs `helm upgrade` from CI. Pull-based GitOps runs a
controller (Argo CD or Flux) inside the cluster that reconciles the cluster to
Git. GitOps removes cluster credentials from CI and corrects drift, at the cost
of operating another component.

**Read**

- Argo CD: https://argo-cd.readthedocs.io/
- Flux: https://fluxcd.io/flux/
- Gateway API (Ingress successor): https://gateway-api.sigs.k8s.io/

## 16. Onboarding a future service

Use the same chart contract so every service behaves the same. The full
procedure — repo topology, namespace strategy, routing choices, dependencies,
CI/CD, and a worked example — is in
[Adding a new service](adding-a-new-service.md).

**Chart contract (standard values)**

| Key | Meaning |
| --- | --- |
| `image.repository`, `image.tag`, `image.pullPolicy` | Artifact and immutability |
| `replicaCount` | Ignored when autoscaling is enabled |
| `service.port`, `service.targetPort` | Service mapping |
| `ingress.enabled`, `ingress.className`, `ingress.host` | External routing |
| `config` | Non-secret env values |
| `secret` | Rendered only when provided |
| `resources.requests`, `resources.limits` | Scheduling and HPA |
| `probes` | `httpGet` paths |
| `securityContext` | Non-root baseline |
| `autoscaling.enabled/min/max/targetCPU` | HPA |

**Checklist**

1. Copy `k8s/go-service-authorization` and rename the chart directory.
2. Update `Chart.yaml`, `_helpers.tpl`, labels, and selectors.
3. Set a unique `ingress.host`.
4. Set requests/limits and probe paths for the new app.
5. Add `values-dev.yaml` and `values-prod.yaml`.
6. Add CI path filters so only the service's files trigger its pipeline.
7. Choose a registry and image tag scheme (SHA).
8. Decide secret handling before the first deploy.
9. Add the service to `docs/` and the README.
10. Run the local `deploy` and `smoke` targets.

**Baseline every service should meet**

- Non-root, no privilege escalation, capabilities dropped.
- Liveness and readiness `httpGet` probes.
- CPU/memory requests and limits.
- Immutable image tags.
- `terminationGracePeriodSeconds` above the app shutdown timeout.
- Secrets never committed in plaintext.
- At least one CI integration check against an ephemeral cluster.

## 17. Troubleshooting

| Symptom | Check | Reference |
| --- | --- | --- |
| `Pending` pods | Node capacity, requests, taints | https://kubernetes.io/docs/concepts/scheduling-eviction/ |
| `ImagePullBackOff` | Image name, tag, registry auth, pull policy | https://kubernetes.io/docs/concepts/containers/images/ |
| `CrashLoopBackOff` | `kubectl logs`, probe failures, config | https://kubernetes.io/docs/tasks/debug/debug-application/ |
| Ingress `502` | Service port/targetPort, readiness, endpoints | https://kubernetes.io/docs/concepts/services-networking/ingress/ |
| HPA `<unknown>` | metrics-server, CPU requests | https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale/ |
| Ingress not routing | Controller ready, `ingressClassName` | https://kubernetes.io/docs/concepts/services-networking/ingress-controllers/ |
| kind cannot bind 80 | Host port in use | https://kind.sigs.k8s.io/docs/user/configuration/ |

## 18. Reference index

Kubernetes

- Concepts: https://kubernetes.io/docs/concepts/
- Tasks: https://kubernetes.io/docs/tasks/
- kubectl: https://kubernetes.io/docs/reference/kubectl/
- API reference: https://kubernetes.io/docs/reference/kubernetes-api/

Local cluster

- kind: https://kind.sigs.k8s.io/
- kind ingress: https://kind.sigs.k8s.io/docs/user/ingress/
- ingress-nginx: https://kubernetes.github.io/ingress-nginx/
- metrics-server: https://github.com/kubernetes-sigs/metrics-server

Packaging

- Helm: https://helm.sh/docs/
- Chart best practices: https://helm.sh/docs/chart_best_practices/
- Kustomize (contrast): https://kubectl.docs.kubernetes.io/guides/introduction/kustomize/

Infrastructure

- Terraform: https://developer.hashicorp.com/terraform/docs
- Helm provider: https://registry.terraform.io/providers/hashicorp/helm/latest/docs
- EKS: https://docs.aws.amazon.com/eks/latest/userguide/

Delivery

- GitHub Actions: https://docs.github.com/en/actions
- GHCR: https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry
- Argo CD: https://argo-cd.readthedocs.io/
- Flux: https://fluxcd.io/flux/

Security

- Pod Security Standards: https://kubernetes.io/docs/concepts/security/pod-security-standards/
- Secrets good practices: https://kubernetes.io/docs/concepts/security/secrets-good-practices/
- Sealed Secrets: https://github.com/bitnami-labs/sealed-secrets
- External Secrets: https://external-secrets.io/
- SOPS: https://github.com/getsops/sops

## Related notes

- [Kubernetes CI/CD Project Structure](kubernetes-cicd-structure.md)
- [Kubernetes architecture and kubectl operations](kubernetes-architecture-and-kubectl.md)
- [Adding a new service](adding-a-new-service.md)
- [Multi-stage Docker build](multi-stage-docker.md)
- [Graceful shutdown and port 8080](graceful-shutdown-port-8080.md)
- [Log fan-out](log-fanout.md)
