# Kubernetes Architecture and kubectl Operations

This note explains how a cluster is layered, which object owns which, and what
`kubectl apply`, `patch`, `rollout`, and friends actually do. It is the mental
model behind the [learning guide](kubernetes-learning-guide.md) and the
[project structure](kubernetes-cicd-structure.md).

> Names in the diagrams and examples (`go-service-k8s`, `app`) are illustrative.
> This repo's first service is `go-service-authorization` in namespace `app-dev`;
> the same object relationships apply.

## 1. The cluster at a glance

```
+----------------------------------------------------------------------+
|                          KUBERNETES CLUSTER                          |
|                                                                      |
|  +------------------------- CONTROL PLANE -------------------------+  |
|  |                                                                 |  |
|  |   kubectl / CI / controllers                                   |  |
|  |        |                                                       |  |
|  |        v                                                       |  |
|  |   +----------------+        +------------------------------+   |  |
|  |   | kube-apiserver | <----> | etcd (cluster state store)   |   |  |
|  |   +----------------+        +------------------------------+   |  |
|  |        ^          ^                                            |  |
|  |        |          |                                            |  |
|  |   +----+-----+    +---------------------+                      |  |
|  |   | kube-    |                          |                      |  |
|  |   | scheduler|                          |                      |  |
|  |   +----------+    +-----------------------+                    |  |
|  |                   | kube-controller-      |                    |  |
|  |                   | manager (reconcilers) |                    |  |
|  |                   +-----------------------+                    |  |
|  |                   +---------------------------+                 |  |
|  |                   | cloud-controller-manager  | (cloud only)    |  |
|  |                   +---------------------------+                 |  |
|  +-----------------------------------------------------------------+  |
|                                |                                     |
|  +-----------------------------|-------- WORKER NODES --------------+ |
|  |                             v                                   | |
|  |  +----------------------- Node 1 ----------------------------+  | |
|  |  | kubelet  ---- watches PodSpec, runs probes, reports     |  | |
|  |  | container runtime (containerd / CRI-O) ---- containers  |  | |
|  |  | kube-proxy ---- Service VIP -> iptables / IPVS / eBPF   |  | |
|  |  |                                                         |  | |
|  |  |   +--------------------- Pod ----------------------+    |  | |
|  |  |   | container "server" :8080                    |    |  | |
|  |  |   | container (optional sidecar)                |    |  | |
|  |  |   | shared network namespace + volumes          |    |  | |
|  |  |   +---------------------------------------------+    |  | |
|  |  +---------------------------------------------------------+  | |
|  +-----------------------------------------------------------------+ |
|                                                                      |
|  Add-ons (run as pods): CoreDNS, ingress-nginx, metrics-server, ...  |
+----------------------------------------------------------------------+
```

The control plane stores desired state and decides what should happen. Nodes
make it real. Nothing in the control plane runs your application containers.

## 2. Control plane components

| Component | Function | If it is down |
| --- | --- | --- |
| `kube-apiserver` | The only front door to the API. Authenticates, authorizes, runs admission, validates, reads/writes etcd. Every client and controller talks to it. | Nothing can be read or changed |
| `etcd` | Distributed key-value store; the cluster's source of truth. Only the API server talks to it directly. | API server cannot persist state |
| `kube-scheduler` | Assigns new pods to nodes using requests, affinity, taints, and topology. | New pods stay `Pending` |
| `kube-controller-manager` | Runs reconcile loops: Deployment, ReplicaSet, Node, Job, EndpointSlice, HPA, and more. | Desired state stops converging |
| `cloud-controller-manager` | Cloud-specific work: load balancers, routes, node lifecycle. Absent on kind. | Cloud resources are not provisioned |

## 3. Node components

| Component | Function |
| --- | --- |
| `kubelet` | Node agent. Watches the API for pods assigned to its node, starts containers, runs probes, reports status back. |
| Container runtime | containerd or CRI-O. Pulls images and runs containers. |
| `kube-proxy` | Programs Service virtual IPs into iptables/IPVS (some CNIs replace it with eBPF). |
| Pods | One or more containers sharing a network namespace and optionally volumes. Ephemeral by design. |

## 4. Object hierarchy (namespaced vs cluster-scoped)

```
Cluster (cluster-scoped objects)
|
+-- Node
+-- Namespace
+-- PersistentVolume
+-- StorageClass
+-- ClusterRole / ClusterRoleBinding
+-- IngressClass
+-- CustomResourceDefinition
|
+-- Namespace "app" (namespaced objects)
    |
    +-- ConfigMap / Secret
    |
    +-- Deployment "go-service-k8s"
    |     |
    |     +-- ReplicaSet "go-service-k8s-<template-hash>"
    |           |
    |           +-- Pod "go-service-k8s-<hash>-<id>"
    |                 |
    |                 +-- Container "server" :8080
    |                       +-- probes (/healthz)
    |                       +-- resources (requests/limits)
    |                       +-- securityContext
    |
    +-- Service "go-service-k8s" (ClusterIP :80 -> :8080)
    |     |
    |     +-- EndpointSlice -> ready Pod IPs
    |
    +-- Ingress "go-service-k8s" (host + path -> Service:80)
    +-- HorizontalPodAutoscaler -> scales the Deployment
    +-- ServiceAccount / Role / RoleBinding
    +-- PersistentVolumeClaim -> PersistentVolume
    +-- NetworkPolicy
```

Key relationships:

- A **Deployment** owns ReplicaSets through `ownerReferences`.
- A **ReplicaSet** owns Pods. Deleting pods makes the ReplicaSet recreate them.
- A **Service** selects Pods by labels and tracks ready Pods in an
  **EndpointSlice**. Labels are the contract.
- An **Ingress** references a Service and port, not pods directly.
- A **namespace** is a naming and policy scope, **not** a network boundary.
  NetworkPolicy provides isolation, and only if the CNI enforces it.
- `Namespace`, `Node`, `PersistentVolume`, `ClusterRole`, and `IngressClass` are
  cluster-scoped and do not live inside a namespace.

## 5. The reconciliation loop

Kubernetes is declarative and level-triggered: you write desired state, and
controllers keep comparing it to actual state.

```
kubectl apply -f deployment.yaml
        |
        v
kube-apiserver: authenticate -> authorize -> admit -> validate
        |
        v
      etcd  <-------------------------------+
                                             |
Deployment controller watches ---------------+
        |  ensures ReplicaSet exists
        v
ReplicaSet controller
        |  ensures N Pods exist
        v
kube-scheduler
        |  binds Pod -> Node (sets nodeName)
        v
kubelet on that node
        |  pulls image, starts container, runs probes
        v
readiness passes -> EndpointSlice gets the Pod IP -> Service routes traffic
        |
        v
status written back to the API (visible in kubectl get/describe)
```

This is why `kubectl apply` does not "run" anything. It writes state; the
controllers and kubelet do the work. It also makes apply idempotent: running it
twice with the same file changes nothing.

## 6. What `kubectl apply` does

`kubectl apply` is **declarative create-or-update**:

- Reads the file (or URL, directory, or stdin).
- For each object: `POST` if it does not exist, otherwise `PATCH` the difference.
- Client-side apply computes a three-way merge between the live object, your
  file, and the `kubectl.kubernetes.io/last-applied-configuration` annotation.
- Server-side apply (`kubectl apply --server-side`) tracks ownership with field
  managers instead of the annotation and is the modern default to prefer.

`kubectl apply` is not the only way to change objects:

| Command | Kind | Behavior | Fails when |
| --- | --- | --- | --- |
| `apply` | declarative | Create or update via merge | Validation/admission rejects |
| `create` | imperative | Create exactly | Object already exists |
| `replace` | imperative | Full overwrite of the object | Object is missing |
| `patch` | imperative | Update only the fields you name | Bad path/type |
| `edit` | interactive | Get, edit in `$EDITOR`, apply | Conflict with a concurrent write |
| `delete` | imperative | Remove; cascades through ownerReferences | Finalizers block it |

Practical notes:

- `kubectl diff -f file.yaml` shows what apply would change (server-side dry run).
- `kubectl apply --dry-run=server -f file.yaml` runs validation and admission
  without persisting.
- Mixing `apply` with `edit`/`patch` can leave the last-applied annotation stale.
  Prefer one method per object, or use server-side apply.
- Helm-managed objects are tracked by Helm, not the apply annotation. Do not
  `kubectl apply` over them; change the chart values and run `helm upgrade`.

## 7. What `patch` does

`patch` changes selected fields without sending the whole object. Three types:

- `--type=strategic` (default for built-in types): merge by field semantics.
- `--type=merge`: JSON merge patch (RFC 7386).
- `--type=json`: JSON Patch (RFC 6902) with explicit operations.

The metrics-server fix in the learning guide is a JSON patch:

```bash
kubectl patch deployment metrics-server -n kube-system --type=json \
  -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
```

Read it as: "append a value to the `args` array of container 0". Because it
changes the pod template, the Deployment controller creates a new ReplicaSet and
rolls the pods.

## 8. What `rollout` does

`rollout` operates on rollout-capable workloads (Deployment, StatefulSet,
DaemonSet):

| Command | Effect |
| --- | --- |
| `kubectl rollout status deploy/x` | Waits until the rollout finishes or times out |
| `kubectl rollout history deploy/x` | Lists revisions and change causes |
| `kubectl rollout undo deploy/x` | Reverts to the previous revision |
| `kubectl rollout undo deploy/x --to-revision=2` | Reverts to a specific revision |
| `kubectl rollout restart deploy/x` | Adds `kubectl.kubernetes.io/restartedAt` to the pod template, forcing a new ReplicaSet |
| `kubectl rollout pause/resume deploy/x` | Freezes/unfreezes changes mid-rollout |

How a rolling update works:

```
Deployment template changes (new image, env, args, ...)
        |
        v
new ReplicaSet (v2) created; old ReplicaSet (v1) kept
        |
        v
scale up v2 by maxSurge        scale down v1 by maxUnavailable
        |                              |
        +-------- repeat until -------+
                                         |
                              all v2 pods ready
                                         |
                              old v1 scaled to zero
```

If readiness never passes, the rollout stalls; with `helm --atomic` or
`kubectl rollout undo`, you return to the last healthy revision. Pods get
`SIGTERM` and have `terminationGracePeriodSeconds` to exit.

## 9. Why `kubectl apply -f <url>` installs ingress-nginx

Two different things share the word "Ingress":

1. **Ingress** is a built-in API type (`networking.k8s.io/v1`). The API server
   can always store it, but it does nothing on its own.
2. **ingress-nginx** is a *controller*: software that watches Ingress objects and
   programs an nginx proxy.

The install command:

```bash
kubectl apply -f https://raw.githubusercontent.com/kubernetes/ingress-nginx/main/deploy/static/provider/kind/deploy.yaml
```

does this:

```
HTTP GET the URL
   |
   v
one multi-document YAML bundle
   |
   v
kubectl splits on "---" and applies each object:
   - Namespace ingress-nginx
   - ServiceAccount + ClusterRole + ClusterRoleBinding + Role/RoleBinding
   - ConfigMap
   - Service (NodePort / LoadBalancer)
   - Deployment (the controller image)
   - admission Jobs (generate/patch webhook certificates)
   - IngressClass "nginx"
   - ValidatingWebhookConfiguration
   |
   v
the Deployment's ReplicaSet creates the controller Pod
   |
   v
the controller watches Ingress objects and writes nginx.conf
```

The API server never runs nginx. It stores the objects; kubelet starts the
controller pod; the controller configures nginx inside that pod. On kind, the
manifest sets `hostPort` 80/443, and `kind-config.yaml` maps host 80/443 to those
ports.

Why an Ingress alone did nothing before this step: there was no controller
watching it. The object existed, but nobody programmed a proxy.

Security and reproducibility:

- Applying a remote URL is convenient but unpinned. For repeatability, vendor
  the manifest or install a pinned Helm chart/Terraform release with a version.
- Review remote manifests before applying them to a cluster with real workloads.

## 10. Request path end to end

```
curl -H "Host: go-service-k8s.local" http://localhost:8081/healthz
   |
   v
kind port mapping: host 8081 -> node container 80
   |
   v
ingress-nginx controller pod (hostPort 80 inside the node)
   |  matches Ingress: host go-service-k8s.local, path "/", class nginx
   v
Service "go-service-k8s" :80
   |  ingress-nginx reads the EndpointSlice and proxies to a ready pod IP
   v
Pod :8080 -> container "server" -> handler.Health
   |
   v
HTTP 200 + JSON envelope
```

## 11. What happens on `kubectl apply -f deployment.yaml`

1. Client discovers the resource, builds a create or merge patch.
2. API server authenticates, authorizes, admits, and validates.
3. Object is written to etcd.
4. Deployment controller reconciles: creates or updates the ReplicaSet.
5. ReplicaSet controller creates pods to match the desired count.
6. Scheduler binds each pod to a node.
7. kubelet pulls the image and starts the container.
8. Probes run; only ready pods enter the EndpointSlice.
9. Service/Ingress traffic can now reach the pod.
10. Status is written back and visible in `kubectl get` / `kubectl describe`.

## 12. Daily kubectl cheat sheet

| Task | Command |
| --- | --- |
| List objects | `kubectl get pods,svc,ingress -n app` |
| Explain a field | `kubectl explain deployment.spec.strategy` |
| Show namespaced vs cluster-scoped | `kubectl api-resources --namespaced=false` |
| Inspect an object | `kubectl describe pod -n app <pod>` |
| Follow logs | `kubectl logs -f -n app deploy/go-service-k8s` |
| Shell into a pod | `kubectl exec -it -n app <pod> -- sh` (not on distroless) |
| Debug a distroless pod | `kubectl debug -it -n app <pod> --image=busybox` |
| Port-forward | `kubectl port-forward -n app svc/go-service-k8s 8080:80` |
| Recent events | `kubectl get events -n app --sort-by=.lastTimestamp` |
| Resource usage | `kubectl top pods -n app` |
| Preview changes | `kubectl diff -f manifest.yaml` |
| Scale manually | `kubectl scale deploy/x --replicas=3 -n app` |
| Change image | `kubectl set image deploy/x server=repo:tag -n app` |
| Check permissions | `kubectl auth can-i delete pods -n app` |
| Switch context/namespace | `kubectl config use-context kind-go-service-k8s` |

Note: `kubectl exec` needs a shell in the image. This service is distroless, so
use `kubectl debug` with an ephemeral container instead.

## 13. Gotchas worth remembering

- Deleting a Pod does not delete the workload; the ReplicaSet recreates it.
- Deleting a Deployment cascades to its ReplicaSets and Pods via ownerReferences.
- Do not set `replicas` on a Deployment that HPA manages; HPA owns that field.
- A Service with no endpoints means label selector mismatch or unready pods.
- An Ingress `502` usually means the Service port/targetPort or readiness.
- Secrets are base64, not encrypted; use Sealed Secrets/SOPS/External Secrets.
- Namespace changes do not isolate network traffic; use NetworkPolicy.
- `kubectl apply` over Helm-managed objects causes drift; change values instead.
- `rollout restart` is the clean way to force pods to restart without an image
  change.

## References

- Cluster components: https://kubernetes.io/docs/concepts/overview/components/
- Cluster architecture: https://kubernetes.io/docs/concepts/architecture/
- Controllers and reconciliation: https://kubernetes.io/docs/concepts/architecture/controller/
- API concepts: https://kubernetes.io/docs/reference/using-api/
- Object management (declarative): https://kubernetes.io/docs/tasks/manage-kubernetes-objects/declarative-config/
- Object management (imperative): https://kubernetes.io/docs/tasks/manage-kubernetes-objects/imperative-config/
- Server-side apply: https://kubernetes.io/docs/reference/using-api/server-side-apply/
- `kubectl patch`: https://kubernetes.io/docs/tasks/manage-kubernetes-objects/update-api-object-kubectl-patch/
- `kubectl apply` reference: https://kubernetes.io/docs/reference/kubectl/generated/kubectl_apply/
- `kubectl rollout` reference: https://kubernetes.io/docs/reference/kubectl/generated/kubectl_rollout/
- Rolling updates: https://kubernetes.io/docs/concepts/workloads/controllers/deployment/#rolling-update-deployment
- Pods: https://kubernetes.io/docs/concepts/workloads/pods/
- ReplicaSets: https://kubernetes.io/docs/concepts/workloads/controllers/replicaset/
- Deployments: https://kubernetes.io/docs/concepts/workloads/controllers/deployment/
- Services: https://kubernetes.io/docs/concepts/services-networking/service/
- EndpointSlices: https://kubernetes.io/docs/concepts/services-networking/endpoint-slices/
- Ingress: https://kubernetes.io/docs/concepts/services-networking/ingress/
- Ingress controllers: https://kubernetes.io/docs/concepts/services-networking/ingress-controllers/
- Namespaces: https://kubernetes.io/docs/concepts/overview/working-with-objects/namespaces/
- HPA: https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale/
- NetworkPolicy: https://kubernetes.io/docs/concepts/services-networking/network-policies/
- RBAC: https://kubernetes.io/docs/reference/access-authn-authz/rbac/
- kube-scheduler: https://kubernetes.io/docs/concepts/scheduling-eviction/kube-scheduler/
- kube-controller-manager: https://kubernetes.io/docs/reference/command-line-tools-reference/kube-controller-manager/
- Cloud controller manager: https://kubernetes.io/docs/concepts/architecture/cloud-controller/
- Add-ons: https://kubernetes.io/docs/concepts/cluster-administration/addons/
- kubectl quick reference: https://kubernetes.io/docs/reference/kubectl/quick-reference/
- ingress-nginx deployment: https://kubernetes.github.io/ingress-nginx/deploy/
- kind + ingress: https://kind.sigs.k8s.io/docs/user/ingress/

## Related notes

- [Kubernetes environment step-by-step learning guide](kubernetes-learning-guide.md)
- [Kubernetes CI/CD Project Structure](kubernetes-cicd-structure.md)
- [Adding a new service](adding-a-new-service.md)
- [Graceful shutdown and port 8080](graceful-shutdown-port-8080.md)
