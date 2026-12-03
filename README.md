# kube-doctor

[![CI](https://github.com/GavinDPinto/kube-doctor/actions/workflows/ci.yml/badge.svg)](https://github.com/GavinDPinto/kube-doctor/actions/workflows/ci.yml)

**kube-doctor** finds unhealthy pods and deployments, works out *why* they are
unhealthy, and tells you how to fix it in plain English, with the evidence
(status lines, events, log lines) and a ready-to-apply command or YAML snippet.

It runs as a standalone CLI (`kube-doctor`) or as a kubectl plugin
(`kubectl doctor`), against a live cluster or offline against a JSON dump.

```console
$ kubectl doctor scan -n analytics
kube-doctor scan  namespace analytics · source: context prod-eu
Scanned 1 pod and 1 deployment: 2 critical, 0 warning, 0 info

 2. CRITICAL analytics/pod/report-generator-74c8d9f6b-9vjxd (container generator)  [OOMKilled]
   Container "generator" was OOMKilled: it hit its 256Mi memory limit
   ...
   Fix
     Raise the memory limit to about 384Mi (1.5x the current peak) ...
     $ kubectl -n analytics set resources deployment/report-generator -c generator --limits=memory=384Mi --requests=memory=128Mi
```

## Contents

- [What it diagnoses](#what-it-diagnoses)
- [Install](#install)
- [Usage](#usage)
- [Offline mode](#offline-mode)
- [Output formats](#output-formats)
- [Sample reports for each failure type](#sample-reports-for-each-failure-type)
- [How it works](#how-it-works)
- [Development](#development)
- [Releasing](#releasing)

## What it diagnoses

| Problem | What kube-doctor checks | Finding IDs |
|---|---|---|
| **CrashLoopBackOff** | Exit code and what it means (1, 126, 127, 137, 139, 143, ...), last logs of the crashed run (`--previous`), known log patterns (dependency unreachable, permission denied, missing file, wrong CPU architecture, port in use, missing env var, panics) | `CrashLoopBackOff` |
| **ImagePullBackOff / ErrImagePull** | Tag that does not exist, private registry without credentials, `imagePullSecrets` that point at a missing Secret, invalid image names, unreachable registries / untrusted TLS, `imagePullPolicy: Never` | `ImagePull/ImageNotFound`, `ImagePull/Unauthorized`, `ImagePull/MissingPullSecret`, `ImagePull/InvalidImageName`, `ImagePull/RegistryUnreachable`, `ImagePull/Failed` |
| **OOMKilled** | Memory request/limit vs. live usage (metrics-server, when available), a suggested new limit (1.5x the peak, rounded) | `OOMKilled` |
| **Pending** | Simulates the scheduler's filters on every node: free CPU/memory after existing requests, taints vs. tolerations, `nodeSelector`, required node affinity, cordoned/NotReady nodes, unbound or missing PVCs (and why: missing StorageClass, no default class, provisioning errors). Spots label typos (`disktype=sdd` vs `ssd`). Falls back on the scheduler's own message without node access. | `Pending/InsufficientResources`, `Pending/UntoleratedTaints`, `Pending/NodeSelectorMismatch`, `Pending/NodeAffinityMismatch`, `Pending/UnboundPVC`, `Pending/MissingPVC`, `Pending/NodesCordoned`, `Pending/Unschedulable` |
| **Failing probes** | Readiness, liveness and startup probes: probe port not exposed by the container, HTTP 404 (wrong path), 5xx (app unhealthy), connection refused (slow start), timeouts; missing `startupProbe` for slow apps | `Probe/ReadinessFailing`, `Probe/LivenessFailing`, `Probe/StartupFailing` |
| **CreateContainerConfigError** | Missing ConfigMap/Secret, missing key (with the keys that *do* exist and a typo suggestion), the env var that references it, `runAsNonRoot` with a root image | `CreateContainerConfigError/MissingConfigMap`, `.../MissingConfigMapKey`, `.../MissingSecret`, `.../MissingSecretKey` |
| **Stuck rollouts** | `ProgressDeadlineExceeded`, which ReplicaSet is new, what its pods are doing, `ReplicaFailure` (quota exceeded, admission webhooks, missing ServiceAccount), paused rollouts, deployments with no available replicas | `Deployment/RolloutStuck`, `Deployment/ReplicaFailure`, `Deployment/Unavailable` |

Every finding has a **severity** (critical, warning, info), the **resource**, the
**root cause**, the **evidence** it is based on, and a concrete **fix** with
commands and, where it helps, a YAML snippet showing exactly what to change in
the right place of the owning Deployment/StatefulSet/Pod. Replicas of the same
workload with the same problem are folded into one finding ("also affects ...").

## Install

### Go

```bash
go install github.com/GavinDPinto/kube-doctor/cmd/kube-doctor@latest
```

To use it as `kubectl doctor`, install the plugin binary too (it must be on your `PATH`):

```bash
go install github.com/GavinDPinto/kube-doctor/cmd/kubectl-doctor@latest
```

### Release binaries

Download `kube-doctor_<version>_<os>_<arch>.tar.gz` (or `kubectl-doctor_...`)
from the [releases page](https://github.com/GavinDPinto/kube-doctor/releases),
extract it and put the binary on your `PATH`.

### Krew (kubectl plugin manager)

Each release attaches a Krew manifest, `doctor.yaml`:

```bash
kubectl krew install --manifest-url=https://github.com/GavinDPinto/kube-doctor/releases/download/<tag>/doctor.yaml
```

```bash
kubectl doctor scan -A
```

The name `doctor` is already used by an unrelated plugin in the central
krew-index, so `kubectl krew install doctor` installs that other plugin. Use the
manifest URL above, or host the manifest in your own
[custom index](https://krew.sigs.k8s.io/docs/user-guide/custom-indexes/).

### From source

```bash
git clone https://github.com/GavinDPinto/kube-doctor && cd kube-doctor
make build          # bin/kube-doctor and bin/kubectl-doctor
```

## Usage

```bash
kube-doctor scan                       # current namespace (from kubeconfig)
kube-doctor scan -n shop               # one namespace
kube-doctor scan -A                    # all namespaces
kube-doctor scan -A --severity warning # hide info findings
kube-doctor scan -A -o markdown > report.md
kube-doctor scan -A --fail-on critical # exit status 2 if anything critical (for CI/cron)

kube-doctor explain pod api-7d4b9c6f5-x2k9p -n shop   # deep single-pod report
kube-doctor explain pod/api-7d4b9c6f5-x2k9p -n shop   # same
```

Every command works the same as `kubectl doctor ...`. The standard kubectl
connection flags are supported: `--kubeconfig`, `--context`, `--cluster`,
`--user`, `-n/--namespace`, `--as`, `--token`, `--server`, and so on.

| Flag | Default | Description |
|---|---|---|
| `-A, --all-namespaces` | | Scan every namespace (`scan` only) |
| `-o, --output` | `text` | `text`, `markdown` or `json` |
| `--from-file` | | Read a dump instead of a cluster (`-` for stdin) |
| `--severity` | `info` | Only show findings at or above `info`, `warning` or `critical` |
| `--fail-on` | `none` | Exit with status 2 when a finding at or above this severity exists |
| `--color` | `auto` | `auto`, `always` or `never` (also `--no-color`, and the `NO_COLOR` env var) |
| `--log-tail` | `20` | Log lines to include for crashing containers |
| `--no-logs` | | Do not fetch container logs |

**Exit status:** 0 on success, 1 on errors, 2 when `--fail-on` matched.

**Permissions.** kube-doctor only reads. It needs `list` on pods, events,
deployments and replicasets in the scanned namespaces, and `get` on
`pods/log`. When needed it also lists nodes and pods in all namespaces (to
compute free node capacity for Pending pods), PVCs, ConfigMaps and Secrets
(only for pods stuck on config or pull-secret errors), and reads
`metrics.k8s.io` for OOMKilled usage. Anything it cannot read is skipped
with a note, and the diagnosis uses what is left. Secret values are dropped as
soon as they are read; only key names are used.

## Offline mode

No cluster access from where you are? Capture the state with kubectl wherever
you do have access, and diagnose it anywhere:

```bash
kubectl get pods,events,deploy,nodes,pvc -A -o json > dump.json
kube-doctor scan --from-file dump.json
kube-doctor explain pod postgres-0 -n data --from-file dump.json
```

Optional extras make the diagnosis sharper: add `rs` so stuck rollouts can tell
old from new ReplicaSets, and `cm` so missing ConfigMap keys come with a list
of the keys that do exist. (Avoid adding `secrets` to a dump you share.)

```bash
kubectl get pods,events,deploy,rs,nodes,pvc,cm -A -o json > dump.json
```

The file may be a `List` (what `kubectl get -o json` prints), several JSON
documents concatenated, or multi-document YAML. With `--from-file`, all
namespaces in the file are scanned unless you pass `-n`. Logs are not part of
a dump; kube-doctor uses the container's termination message instead when it
holds the log tail (`terminationMessagePolicy: FallbackToLogsOnError`).

Try it with the example dump in this repo, which contains every failure
scenario:

```bash
make demo
# or
go run ./cmd/kube-doctor scan --from-file examples/cluster-dump.json
```

## Output formats

- **`text`** (default): a colored terminal report. Colors switch off when
  output is not a terminal, with `--color never`, or when `NO_COLOR` is set.
- **`markdown`**: a summary table followed by a section per finding, ready to
  paste into an issue, a PR or a chat. See
  [testdata/golden/scan.md](testdata/golden/scan.md) for the full report of the
  example dump.
- **`json`**: stable, machine-readable output for scripts and dashboards. See
  [testdata/golden/scan.json](testdata/golden/scan.json).

```json
{
  "scope": "all namespaces",
  "source": "file examples/cluster-dump.json",
  "podsScanned": 27,
  "deploymentsScanned": 17,
  "summary": { "critical": 17, "warning": 2, "info": 0 },
  "findings": [
    {
      "id": "OOMKilled",
      "severity": "critical",
      "resource": { "kind": "Pod", "namespace": "analytics", "name": "report-generator-74c8d9f6b-9vjxd", "container": "generator" },
      "title": "Container \"generator\" was OOMKilled: it hit its 256Mi memory limit",
      "rootCause": "The container tried to use more than its 256Mi memory limit, ...",
      "evidence": ["Last state: Terminated (reason OOMKilled, exit code 137)", "..."],
      "fix": { "summary": "Raise the memory limit to about 384Mi ...", "commands": ["..."], "yaml": "..." },
      "owner": "Deployment/report-generator"
    }
  ]
}
```

`explain pod` prints the pod's status, conditions, containers (state, restarts,
requests/limits, probes), its event timeline and the full diagnosis. Samples:
[text](testdata/golden/explain.txt), [Markdown](testdata/golden/explain.md),
[JSON](testdata/golden/explain.json).

## Sample reports for each failure type

These are the real outputs for the test fixtures in
[`testdata/scenarios`](testdata/scenarios). Each fixture is a
`kubectl get -o json` dump of a five-node cluster (one control-plane node,
three workers, one tainted GPU node) plus the broken workload. The same
outputs are checked by the test suite, so they always match the code.

<!-- samples:start (generated by go run ./hack/readmegen; do not edit) -->

### CrashLoopBackOff

<details open>
<summary><b>CrashLoopBackOff: the app exits with code 1 because its database is unreachable</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/crashloop.json -n shop
kube-doctor scan  namespace shop · source: file crashloop.json
Scanned 2 pods and 1 deployment: 2 critical, 0 warning, 0 info

 1. CRITICAL shop/deployment/api  [Deployment/Unavailable]
   No replicas available (0 of 2): the application is down

   Why
     None of the pods of this Deployment are available (status: CrashLoopBackOff). The pod findings
     below explain why.

   Evidence
     • Replicas: 2 desired, 2 updated, 0 ready, 0 available, 2 unavailable
     • Pod api-7d4b9c6f5-q8m4z: CrashLoopBackOff
     • Pod api-7d4b9c6f5-x2k9p: CrashLoopBackOff

   Fix
     Fix the pod problems reported below; the Deployment recovers by itself once the pods become
     ready.
     $ kubectl -n shop rollout status deployment/api

 2. CRITICAL shop/pod/api-7d4b9c6f5-q8m4z (container api)  [CrashLoopBackOff]
   Container "api" keeps crashing (exit code 1, 13 restarts)
   owner: Deployment/api · also affects 1 more: api-7d4b9c6f5-x2k9p

   Why
     The container starts and then exits: the application failed with a generic error (code 1),
     usually an unhandled exception or a failed startup check. Kubernetes restarts it with a growing
     delay (up to 5 minutes), which is what CrashLoopBackOff means. The logs show that the
     application cannot reach a service it depends on (a database, cache or API) and exits at
     startup.

   Evidence
     • State: Waiting (CrashLoopBackOff): back-off 5m0s restarting failed container=api pod=api-7d4b9c6f5-q8m4z_shop(0c4b)
     • Last state: Terminated (reason Error, exit code 1) with a 4-line termination message
     • Restart count: 13
     • Event Warning BackOff (x213): Back-off restarting failed container api in pod api-7d4b9c6f5-q8m4z_shop(0c4b)
     • Log lines below come from the container's termination message (the tail of the crashed run).
     • Log: 2026-11-05T09:58:42Z ERROR failed to connect to postgres: dial tcp 10.96.14.20:5432: connect: connection refused

   Last log lines
     │ 2026-11-05T09:58:41Z INFO  starting shop-api v2.14.0
     │ 2026-11-05T09:58:41Z INFO  loading config from /etc/shop/config.yaml
     │ 2026-11-05T09:58:42Z ERROR failed to connect to postgres: dial tcp 10.96.14.20:5432: connect: connection refused
     │ 2026-11-05T09:58:42Z FATAL exiting: database unavailable

   Fix
     Check that the dependency is running and its Service name, port and credentials in the app's
     configuration are right. Consider retrying with back-off at startup instead of exiting.
     $ kubectl -n shop logs api-7d4b9c6f5-q8m4z -c api --previous --tail=50
     $ kubectl -n shop rollout restart deployment/api   # after fixing the config
```

</details>

### ImagePullBackOff / ErrImagePull

<details>
<summary><b>ImagePullBackOff: the image tag does not exist</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/imagepull-badtag.json -n batch
kube-doctor scan  namespace batch · source: file imagepull-badtag.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL batch/pod/worker-5f7b8c9d6-tz4lq (container worker)  [ImagePull/ImageNotFound]
   Image tag "v2.31" does not exist in ghcr.io/acme/worker
   owner: Deployment/worker

   Why
     The registry has the repository ghcr.io/acme/worker but no image with tag "v2.31". The tag is
     mistyped, was never pushed, or was deleted.

   Evidence
     • State: Waiting (ImagePullBackOff): Back-off pulling image "ghcr.io/acme/worker:v2.31"
     • Image: ghcr.io/acme/worker:v2.31
     • Event Warning Failed (x7): Failed to pull image "ghcr.io/acme/worker:v2.31": rpc error: code = NotFound desc = failed to pull and unpack image "ghcr.io/acme/worker:v2.31": failed to resolve reference "ghcr.io/acme/worker:v2.31": ghcr.io/acme/worker:v2.31: not found

   Fix
     Point the container at a tag that exists. List the available tags, then update the image.
     $ crane ls ghcr.io/acme/worker   # or: skopeo list-tags docker://ghcr.io/acme/worker
     $ kubectl -n batch set image deployment/worker worker=ghcr.io/acme/worker:<existing-tag>

     # kubectl -n batch edit deployment/worker
     spec:
       template:
         spec:
           containers:
             - name: worker
               image: ghcr.io/acme/worker:<existing-tag>
```

</details>

<details>
<summary><b>ErrImagePull: private registry, no imagePullSecrets</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/imagepull-private.json -n payments
kube-doctor scan  namespace payments · source: file imagepull-private.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL payments/pod/ledger-8d6c5b4a3-wq7rt (container ledger)  [ImagePull/Unauthorized]
   Registry registry.acme.io refused to serve payments/ledger without valid credentials
   owner: Deployment/ledger

   Why
     registry.acme.io/payments/ledger:4.2.0 is a private image and the pod has no imagePullSecrets
     (and its ServiceAccount "default" provides none that work), so the pull is anonymous and gets
     rejected.

   Evidence
     • State: Waiting (ErrImagePull): failed to pull and unpack image "registry.acme.io/payments/ledger:4.2.0": failed to resolve reference "registry.acme.io/payments/ledger:4.2.0": failed to authorize: failed to fetch anonymous token: unexpected status from GET request to https://registry.acme.io/token?scope=repository%3Apayments%2Fledger%3Apull&service=registry.acme.io: 401 Unauthorized
     • Image: registry.acme.io/payments/ledger:4.2.0
     • Event Warning Failed (x5): Failed to pull image "registry.acme.io/payments/ledger:4.2.0": failed to pull and unpack image "registry.acme.io/payments/ledger:4.2.0": failed to resolve reference "registry.acme.io/payments/ledger:4.2.0": failed to authorize: failed to fetch anonymous token: unexpected status from GET request to https://registry.acme.io/token?scope=repository%3Apayments%2Fledger%3Apull&service=registry.acme.i...

   Fix
     Create a docker-registry Secret with credentials for the registry and reference it from the pod
     template (or attach it to the ServiceAccount).
     $ kubectl -n payments create secret docker-registry regcred --docker-server=registry.acme.io --docker-username=<user> --docker-password=<token>
     $ kubectl -n payments patch serviceaccount default -p '{"imagePullSecrets":[{"name":"regcred"}]}'   # alternative to editing the pod template

     # kubectl -n payments edit deployment/ledger
     spec:
       template:
         spec:
           imagePullSecrets:
             - name: regcred
```

</details>

<details>
<summary><b>ImagePullBackOff: the referenced imagePullSecret does not exist</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/imagepull-missing-secret.json -n billing
kube-doctor scan  namespace billing · source: file imagepull-missing-secret.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL billing/pod/invoicer-6b5a4c3d2-hx8mn (container invoicer)  [ImagePull/MissingPullSecret]
   imagePullSecret "regcred-billing" does not exist
   owner: Deployment/invoicer

   Why
     The pod references the imagePullSecret "regcred-billing", but no such Secret exists in
     namespace billing, so the kubelet pulls registry.acme.io without credentials and the private
     registry rejects it.

   Evidence
     • State: Waiting (ImagePullBackOff): Back-off pulling image "registry.acme.io/billing/invoicer:1.8.3"
     • Image: registry.acme.io/billing/invoicer:1.8.3
     • Event Warning Failed (x6): Failed to pull image "registry.acme.io/billing/invoicer:1.8.3": failed to pull and unpack image "registry.acme.io/billing/invoicer:1.8.3": failed to resolve reference "registry.acme.io/billing/invoicer:1.8.3": pull access denied, repository does not exist or may require authorization: authorization failed: no basic auth credentials
     • Event Warning FailedToRetrieveImagePullSecret (x18): Unable to retrieve some image pull secrets (regcred-billing); attempting to pull the image may not succeed.

   Fix
     Create the Secret in namespace billing with credentials for registry.acme.io (Secrets are
     namespaced, so a copy in another namespace does not count).
     $ kubectl -n billing create secret docker-registry regcred-billing --docker-server=registry.acme.io --docker-username=<user> --docker-password=<token>
```

</details>

### OOMKilled

<details>
<summary><b>OOMKilled: the container exceeds its 256Mi memory limit</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/oomkilled.json -n analytics
kube-doctor scan  namespace analytics · source: file oomkilled.json
Scanned 1 pod and 1 deployment: 2 critical, 0 warning, 0 info

 1. CRITICAL analytics/deployment/report-generator  [Deployment/Unavailable]
   No replicas available (0 of 1): the application is down

   Why
     None of the pods of this Deployment are available (status: CrashLoopBackOff). The pod findings
     below explain why.

   Evidence
     • Replicas: 1 desired, 1 updated, 0 ready, 0 available, 1 unavailable
     • Pod report-generator-74c8d9f6b-9vjxd: CrashLoopBackOff

   Fix
     Fix the pod problems reported below; the Deployment recovers by itself once the pods become
     ready.
     $ kubectl -n analytics rollout status deployment/report-generator

 2. CRITICAL analytics/pod/report-generator-74c8d9f6b-9vjxd (container generator)  [OOMKilled]
   Container "generator" was OOMKilled: it hit its 256Mi memory limit
   owner: Deployment/report-generator

   Why
     The container tried to use more than its 256Mi memory limit, so the kernel killed it (exit code
     137). Either the limit is too low for the workload, or the application leaks memory.

   Evidence
     • State: Waiting (CrashLoopBackOff): back-off 2m40s restarting failed container=generator pod=report-generator-74c8d9f6b-9vjxd_analytics(5e1f)
     • Last state: Terminated (reason OOMKilled, exit code 137)
     • Restart count: 6
     • Memory request: 128Mi, limit: 256Mi
     • Usage at the time of the kill: at least 256Mi (the kernel kills the container when it reaches its limit)
     • Event Warning BackOff (x31): Back-off restarting failed container generator in pod report-generator-74c8d9f6b-9vjxd_analytics(5e1f)

   Fix
     Raise the memory limit to about 384Mi (1.5x the current peak) and watch usage after the change.
     If usage keeps climbing to any limit, look for a memory leak instead. For JVM/Node.js apps,
     size the heap to ~75% of the limit.
     $ kubectl -n analytics set resources deployment/report-generator -c generator --limits=memory=384Mi --requests=memory=128Mi
     $ kubectl -n analytics top pod report-generator-74c8d9f6b-9vjxd --containers   # watch usage afterwards

     # kubectl -n analytics edit deployment/report-generator
     spec:
       template:
         spec:
           containers:
             - name: generator
               resources:
                 requests:
                   memory: 128Mi
                 limits:
                   memory: 384Mi
```

</details>

### Pending

<details>
<summary><b>Pending: no node has enough free CPU and memory</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/pending-resources.json -n ml
kube-doctor scan  namespace ml · source: file pending-resources.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL ml/pod/trainer-6d8f9b7c5-l2v6k  [Pending/InsufficientResources]
   Not enough free CPU and memory on the nodes the pod is allowed to use
   owner: Deployment/trainer

   Why
     The pod requests cpu 6 and memory 24Gi. 4 of the 5 nodes do not have that much unreserved CPU
     and memory, and the ones that do are ruled out: gpu-1 (nvidia.com/gpu=present:NoSchedule).
     Requests are reserved capacity: the scheduler adds up the requests of pods already on each
     node, regardless of their actual usage.

   Evidence
     • Phase: Pending for 40m, not scheduled to any node
     • Event Warning FailedScheduling: 0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 3 Insufficient cpu, 3 Insufficient memory. preemption: 0/5 nodes are available: 2 Preemption is not helpful for scheduling, 3 No preemption victims found for incoming pod.
     • Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; insufficient cpu: pod requests 6, node has 2 free of 2 allocatable; insufficient memory: pod requests 24Gi, node has 8Gi free of 8Gi allocatable
     • Node gpu-1: nvidia.com/gpu=present:NoSchedule
     • Node worker-1: insufficient cpu: pod requests 6, node has 1850m free of 4 allocatable; insufficient memory: pod requests 24Gi, node has 7.9Gi free of 16Gi allocatable
     • Node worker-2: insufficient cpu: pod requests 6, node has 1850m free of 4 allocatable; insufficient memory: pod requests 24Gi, node has 7.9Gi free of 16Gi allocatable
     • Node worker-3: insufficient cpu: pod requests 6, node has 2 free of 4 allocatable; insufficient memory: pod requests 24Gi, node has 8Gi free of 16Gi allocatable

   Fix
     Lower the pod's requests to what it really uses, free up capacity (scale down or remove unused
     workloads), or add nodes / let the cluster autoscaler add them.
     $ kubectl describe nodes | grep -A8 'Allocated resources'
     $ kubectl top nodes

     # kubectl -n ml edit deployment/trainer
     spec:
       template:
         spec:
           containers:
             - name: trainer
               resources:
                 requests:
                   cpu: 3   # was 6; size to observed usage
                   memory: 12Gi   # was 24Gi
```

</details>

<details>
<summary><b>Pending: the only matching node is tainted and the pod has no toleration</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/pending-taints.json -n ml
kube-doctor scan  namespace ml · source: file pending-taints.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL ml/pod/cuda-train-5c7d6e8f9-p9x3c  [Pending/UntoleratedTaints]
   Pod does not tolerate the taint nvidia.com/gpu=present:NoSchedule on the nodes it can use
   owner: Deployment/cuda-train

   Why
     Taints repel pods that do not explicitly tolerate them. The only node that matches the pod's
     nodeSelector/affinity (gpu-1) carries the taint nvidia.com/gpu=present:NoSchedule and the pod
     has no matching toleration. Across all 5 nodes, other blockers are: insufficient resources (2
     nodes), nodeSelector mismatch (4 nodes).

   Evidence
     • Phase: Pending for 15m, not scheduled to any node
     • Event Warning FailedScheduling: 0/5 nodes are available: 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 4 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
     • Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; label accelerator missing (want "nvidia-a100")
     • Node gpu-1: nvidia.com/gpu=present:NoSchedule
     • Node worker-1: label accelerator missing (want "nvidia-a100"); insufficient cpu: pod requests 2, node has 1850m free of 4 allocatable; insufficient memory: pod requests 8Gi, node has 7.9Gi free of 16Gi allocatable
     • Node worker-2: label accelerator missing (want "nvidia-a100"); insufficient cpu: pod requests 2, node has 1850m free of 4 allocatable; insufficient memory: pod requests 8Gi, node has 7.9Gi free of 16Gi allocatable
     • Node worker-3: label accelerator missing (want "nvidia-a100")

   Fix
     If the pod is meant to run on these dedicated nodes, add a toleration. Otherwise schedule it on
     nodes without the taint, or remove the taint if it was left over.
     $ kubectl taint nodes <node> nvidia.com/gpu:NoSchedule-   # remove the taint instead

     # kubectl -n ml edit deployment/cuda-train
     spec:
       template:
         spec:
           tolerations:
             - key: nvidia.com/gpu
               operator: Equal
               value: present
               effect: NoSchedule
```

</details>

<details>
<summary><b>Pending: nodeSelector has a typo and matches no node</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/pending-nodeselector.json -n cache
kube-doctor scan  namespace cache · source: file pending-nodeselector.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL cache/pod/redis-7c6b5d4e3-f5g7h  [Pending/NodeSelectorMismatch]
   No node matches nodeSelector disktype=sdd
   owner: Deployment/redis

   Why
     The pod may only run on nodes labelled disktype=sdd, and none of the 5 nodes has those labels.
     Nodes do have disktype="ssd"; "sdd" looks like a typo. Across all 5 nodes, other blockers are:
     untolerated taints (2 nodes).

   Evidence
     • Phase: Pending for 22m, not scheduled to any node
     • Event Warning FailedScheduling: 0/5 nodes are available: 5 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
     • Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; label disktype missing (want "sdd")
     • Node gpu-1: nvidia.com/gpu=present:NoSchedule; label disktype missing (want "sdd")
     • Node worker-1: label disktype="ssd" (want "sdd")
     • Node worker-2: label disktype="ssd" (want "sdd")
     • Node worker-3: label disktype="hdd" (want "sdd")

   Fix
     Fix the nodeSelector to match labels that exist (kubectl get nodes --show-labels), or label the
     intended nodes.
     $ kubectl get nodes --show-labels
     $ kubectl label node <node> disktype=sdd

     # kubectl -n cache edit deployment/redis
     spec:
       template:
         spec:
           nodeSelector:
             disktype: <value-that-exists>   # was sdd
```

</details>

<details>
<summary><b>Pending: required node affinity asks for a zone with no nodes</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/pending-affinity.json -n reporting
kube-doctor scan  namespace reporting · source: file pending-affinity.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL reporting/pod/eu-reporting-8b7c6d5e4-n4m2b  [Pending/NodeAffinityMismatch]
   No node satisfies the pod's required node affinity
   owner: Deployment/eu-reporting

   Why
     requiredDuringSchedulingIgnoredDuringExecution demands topology.kubernetes.io/zone In
     (eu-west-1d), and none of the 5 nodes matches. Unlike preferred affinity, required affinity is
     a hard rule. Across all 5 nodes, other blockers are: untolerated taints (2 nodes).

   Evidence
     • Phase: Pending for 18m, not scheduled to any node
     • Event Warning FailedScheduling: 0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 4 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
     • Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
     • Node gpu-1: nvidia.com/gpu=present:NoSchedule; does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
     • Node worker-1: does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
     • Node worker-2: does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
     • Node worker-3: does not satisfy topology.kubernetes.io/zone In (eu-west-1d)

   Fix
     Correct the affinity values to labels that exist, label suitable nodes, or relax the rule to
     preferredDuringSchedulingIgnoredDuringExecution.
     $ kubectl get nodes -L topology.kubernetes.io/zone,node.kubernetes.io/instance-type,kubernetes.io/arch

     # kubectl -n reporting edit deployment/eu-reporting
     spec:
       template:
         spec:
           affinity:
             nodeAffinity:
               requiredDuringSchedulingIgnoredDuringExecution:
                 nodeSelectorTerms:
                   - matchExpressions:
                       - key: topology.kubernetes.io/zone
                         operator: In
                         values: [<value-that-exists>]   # was eu-west-1d
```

</details>

<details>
<summary><b>Pending: the pod's PVC cannot bind because its StorageClass does not exist</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/pending-pvc.json -n data
kube-doctor scan  namespace data · source: file pending-pvc.json
Scanned 1 pod and 0 deployments: 1 critical, 0 warning, 0 info

 1. CRITICAL data/pod/postgres-0  [Pending/UnboundPVC]
   PersistentVolumeClaim "data-postgres-0" is not bound
   owner: StatefulSet/postgres

   Why
     The PVC asks for StorageClass "fast-ssd", which does not exist, so no volume can be provisioned
     and the pod cannot be scheduled.

   Evidence
     • Phase: Pending for 25m, not scheduled to any node
     • Event Warning FailedScheduling: 0/5 nodes are available: pod has unbound immediate PersistentVolumeClaims. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
     • PVC data-postgres-0: phase Pending, storageClassName fast-ssd, requests 50Gi, accessModes [ReadWriteOnce]
     • Event Warning ProvisioningFailed (x102): storageclass.storage.k8s.io "fast-ssd" not found

   Fix
     Use an existing StorageClass name (see kubectl get storageclass). storageClassName is immutable
     on a PVC, so delete and recreate the claim.
     $ kubectl get storageclass
     $ kubectl -n data describe pvc data-postgres-0

     apiVersion: v1
     kind: PersistentVolumeClaim
     metadata:
       name: data-postgres-0
       namespace: data
     spec:
       storageClassName: <existing-class>   # was "fast-ssd"
       accessModes: ["ReadWriteOnce"]
       resources:
         requests:
           storage: 50Gi
```

</details>

### Failing probes

<details>
<summary><b>Readiness probe checks port 8080 but the app listens on 3000</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/probe-readiness.json -n web
kube-doctor scan  namespace web · source: file probe-readiness.json
Scanned 2 pods and 1 deployment: 2 critical, 0 warning, 0 info

 1. CRITICAL web/deployment/catalog  [Deployment/Unavailable]
   No replicas available (0 of 2): the application is down

   Why
     None of the pods of this Deployment are available (status: Running (not ready)). The pod
     findings below explain why.

   Evidence
     • Replicas: 2 desired, 2 updated, 0 ready, 0 available, 2 unavailable
     • Pod catalog-58d7c6b9f-d7f2k: Running (not ready)
     • Pod catalog-58d7c6b9f-w3z8q: Running (not ready)

   Fix
     Fix the pod problems reported below; the Deployment recovers by itself once the pods become
     ready.
     $ kubectl -n web rollout status deployment/catalog

 2. CRITICAL web/pod/catalog-58d7c6b9f-d7f2k (container catalog)  [Probe/ReadinessFailing]
   Readiness probe is failing for container "catalog", so it gets no traffic
   owner: Deployment/catalog · also affects 1 more: catalog-58d7c6b9f-w3z8q

   Why
     While the readiness probe fails, the pod is removed from Service endpoints and receives no
     traffic. During a rollout, it also stops the rollout from progressing. The probe is
     misconfigured: the probe checks port 8080, but the container listens on 3000, so it can never
     succeed.

   Evidence
     • State: Running, ready=false, restarts=0
     • Readiness probe: http GET :8080/ready (initialDelaySeconds=5, periodSeconds=10, timeoutSeconds=1, failureThreshold=3)
     • Event Warning Unhealthy (x718): Readiness probe failed: Get "http://10.244.2.31:8080/ready": dial tcp 10.244.2.31:8080: connect: connection refused

   Fix
     Point the probe at the port the app actually listens on (3000).

     # kubectl -n web edit deployment/catalog
     spec:
       template:
         spec:
           containers:
             - name: catalog
               readinessProbe:
                 httpGet:
                   path: /ready
                   port: 3000
```

</details>

<details>
<summary><b>Liveness probe times out and keeps restarting the container</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/probe-liveness.json -n search
kube-doctor scan  namespace search · source: file probe-liveness.json
Scanned 1 pod and 1 deployment: 0 critical, 1 warning, 0 info

 1. WARNING  search/pod/indexer-9f8e7d6c5-k8s2j (container indexer)  [Probe/LivenessFailing]
   Liveness probe keeps failing and restarts container "indexer" (9 restarts)
   owner: Deployment/indexer

   Why
     Each time the liveness probe fails failureThreshold times in a row, the kubelet kills and
     restarts the container. The probe times out: the app takes longer than timeoutSeconds=1 to
     answer. This happens when the app is overloaded, CPU-throttled, or the health check does
     expensive work. The liveness probe starts after only 5s and there is no startupProbe, so a
     slow-starting app is killed before it is up.

   Evidence
     • State: Running, ready=true, restarts=9
     • Last state: Terminated (reason Error, exit code 143)
     • Liveness probe: http GET :9200/healthz (initialDelaySeconds=5, periodSeconds=10, timeoutSeconds=1, failureThreshold=3)
     • Event Warning Unhealthy (x27): Liveness probe failed: Get "http://10.244.1.17:9200/healthz": context deadline exceeded (Client.Timeout exceeded while awaiting headers)
     • Event Normal Killing (x9): Container indexer failed liveness probe, will be restarted

   Fix
     Make the health endpoint cheap, give the container more CPU if it is throttled, and raise
     timeoutSeconds.

     # kubectl -n search edit deployment/indexer
     spec:
       template:
         spec:
           containers:
             - name: indexer
               livenessProbe:
                 httpGet:
                   path: /healthz
                   port: 9200
                 timeoutSeconds: 5   # was 1
                 failureThreshold: 5
```

</details>

### CreateContainerConfigError

<details>
<summary><b>CreateContainerConfigError: env var reads a ConfigMap key that does not exist</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/configmap-key.json -n orders
kube-doctor scan  namespace orders · source: file configmap-key.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL orders/pod/orders-api-6f5e4d3c2-b7n4m (container api)  [CreateContainerConfigError/MissingConfigMapKey]
   ConfigMap "orders-config" has no key "DATABASE_URL"
   owner: Deployment/orders-api

   Why
     The container reads key "DATABASE_URL" from ConfigMap orders/orders-config (for env var
     DATABASE_URL), but that key does not exist, so the kubelet refuses to create the container. The
     configmap has a key "DATABASE_URI", which looks like what was meant.

   Evidence
     • State: Waiting (CreateContainerConfigError): couldn't find key DATABASE_URL in ConfigMap orders/orders-config
     • Event Warning Failed (x66): Error: couldn't find key DATABASE_URL in ConfigMap orders/orders-config
     • Env var DATABASE_URL reads key "DATABASE_URL" from ConfigMap orders-config
     • ConfigMap orders-config has keys: CACHE_TTL, DATABASE_URI, LOG_LEVEL

   Fix
     Either fix the reference to use key "DATABASE_URI", or add key "DATABASE_URL" to the configmap.
     The kubelet keeps retrying, so the container starts on its own once this is fixed; no restart
     is needed.
     $ kubectl -n orders patch configmap orders-config --type merge -p '{"data":{"DATABASE_URL":"<value>"}}'

     # kubectl -n orders edit deployment/orders-api
     spec:
       template:
         spec:
           containers:
             - name: api
               env:
                 - name: DATABASE_URL
                   valueFrom:
                     configMapKeyRef:
                       name: orders-config
                       key: DATABASE_URI   # was "DATABASE_URL"
```

</details>

<details>
<summary><b>CreateContainerConfigError: env var reads a Secret that does not exist</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/secret-missing.json -n orders
kube-doctor scan  namespace orders · source: file secret-missing.json
Scanned 1 pod and 1 deployment: 1 critical, 0 warning, 0 info

 1. CRITICAL orders/pod/notifier-5d4c3b2a1-z9x8c (container notifier)  [CreateContainerConfigError/MissingSecret]
   Secret "smtp-credentials" does not exist
   owner: Deployment/notifier

   Why
     The container's environment comes from Secret "smtp-credentials", which does not exist in
     namespace orders, so the kubelet refuses to create the container. There is a Secret named
     "smtp-credential"; the reference may be a typo.

   Evidence
     • State: Waiting (CreateContainerConfigError): secret "smtp-credentials" not found
     • Event Warning Failed (x95): Error: secret "smtp-credentials" not found
     • Referenced by: SMTP_PASSWORD

   Fix
     Create the Secret in namespace orders (they are namespaced, so a copy elsewhere does not
     count), fix the name in the pod template, or mark the reference optional: true. The kubelet
     keeps retrying, so the container starts on its own once this is fixed; no restart is needed.
     $ kubectl -n orders create secret generic smtp-credentials --from-literal=KEY=<value>

     apiVersion: v1
     kind: Secret
     metadata:
       name: smtp-credentials
       namespace: orders
     type: Opaque
     stringData:
       password: "<value>"
```

</details>

### Deployment stuck mid-rollout

<details>
<summary><b>Deployment rollout stuck: new pods never become ready (HTTP 503)</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/rollout-stuck.json -n web
kube-doctor scan  namespace web · source: file rollout-stuck.json
Scanned 4 pods and 1 deployment: 1 critical, 1 warning, 0 info

 1. CRITICAL web/deployment/checkout  [Deployment/RolloutStuck]
   Rollout is stuck: 1 of 3 replicas updated, deadline of 600s exceeded

   Why
     The rollout to revision 8 made no progress for 600s, so Kubernetes marked it as failed. It does
     not roll back on its own: the old pods keep serving (3 available), but the new ones never
     become ready. Status of the new pods: Running (not ready) (the pod findings below explain why).

   Evidence
     • Replicas: 3 desired, 1 updated, 3 ready, 3 available, 1 unavailable
     • Condition Progressing=False reason=ProgressDeadlineExceeded: ReplicaSet "checkout-7f6d5c4b3" has timed out progressing.
     • Pod checkout-64b8c7d9e-c5v8n [old]: Running
     • Pod checkout-64b8c7d9e-g2h6j [old]: Running
     • Pod checkout-64b8c7d9e-t9r3e [old]: Running
     • Pod checkout-7f6d5c4b3-m4x7p [new]: Running (not ready)

   Fix
     Fix the problem with the new pods and apply the corrected manifest, which starts a new rollout.
     To restore service right away, roll back to the previous revision.
     $ kubectl -n web rollout undo deployment/checkout
     $ kubectl -n web rollout status deployment/checkout
     $ kubectl -n web rollout history deployment/checkout

 2. WARNING  web/pod/checkout-7f6d5c4b3-m4x7p (container checkout)  [Probe/ReadinessFailing]
   Readiness probe is failing for container "checkout", so it gets no traffic
   owner: Deployment/checkout

   Why
     While the readiness probe fails, the pod is removed from Service endpoints and receives no
     traffic. During a rollout, it also stops the rollout from progressing. The app answers the
     probe with an HTTP 5xx error: it is running, but reports itself unhealthy, usually because a
     dependency it checks (database, cache, downstream API) is unavailable.

   Evidence
     • State: Running, ready=false, restarts=0
     • Readiness probe: http GET :8080/healthz/ready (initialDelaySeconds=10, periodSeconds=5, timeoutSeconds=2, failureThreshold=3)
     • Event Warning Unhealthy (x296): Readiness probe failed: HTTP probe failed with statuscode: 503

   Fix
     Check the app logs for why its health endpoint fails. Readiness checks may include
     dependencies; liveness checks should not, or one broken dependency restarts every pod.
     $ kubectl -n web logs checkout-7f6d5c4b3-m4x7p -c checkout --tail=50
```

</details>

### Healthy namespace

<details>
<summary><b>Healthy cluster with nothing to report</b></summary>

```console
$ kube-doctor scan --from-file testdata/scenarios/healthy.json -n default
kube-doctor scan  namespace default · source: file healthy.json
Scanned 5 pods and 2 deployments: no problems found
```

</details>

<!-- samples:end -->

## How it works

1. **Collect.** A snapshot of pods, events, deployments, replicasets, nodes,
   PVCs (and ConfigMaps/Secrets only when a pod needs them) is read from the API
   server, or parsed from the dump file. Both paths produce the same snapshot,
   so every rule works offline.
2. **Diagnose.** Each pod is checked container by container. Waiting reasons
   (`CrashLoopBackOff`, `ImagePullBackOff`, `CreateContainerConfigError`, ...),
   last termination state (`OOMKilled`, exit codes), probe failure events and
   scheduling conditions route the pod to a rule, which reads the relevant
   events, spec and logs to find the root cause. Crash loops caused by OOM kills
   or liveness probes are reported as such, not as generic crashes. For
   Pending pods, kube-doctor re-runs the scheduler's main filters per node:
   nodes the pod's selector/affinity rule out are not candidates, so whatever
   blocks the remaining nodes is reported as the cause.
3. **Group and rank.** Replicas with the same problem are folded together and
   findings are sorted by severity, then namespace and resource.
4. **Render** as text, Markdown or JSON.

## Development

```bash
make test        # go test ./...
make test-race   # race detector + coverage
make lint        # gofmt, go vet, staticcheck
make build       # bin/kube-doctor, bin/kubectl-doctor
make help        # all targets
```

No cluster is needed for any of it. The tests run every scenario twice:

- **offline**, through `--from-file` parsing of the JSON fixture, and
- **live**, by loading the same fixture into client-go's fake clientset
  (`k8s.io/client-go/kubernetes/fake`) and diagnosing through the API code
  path, including log fetching and RBAC failures; OOMKilled usage comes from
  the fake metrics clientset.

Layout:

| Path | Contents |
|---|---|
| `cmd/kube-doctor`, `cmd/kubectl-doctor` | Entry points (same program, two names) |
| `internal/cluster` | Snapshot collection from the API or a dump file |
| `internal/diagnose` | The rules: one file per failure type |
| `internal/render` | Text, Markdown and JSON output |
| `internal/cli` | Commands and flags |
| `internal/fixtures` | Builders for the test scenarios |
| `testdata/scenarios` | Generated JSON fixtures, one per failure scenario |
| `testdata/golden` | Expected outputs (also used in this README) |
| `examples/cluster-dump.json` | All scenarios in one dump |

To add or change a scenario, edit `internal/fixtures/scenarios.go`, then:

```bash
make fixtures                   # regenerate testdata/scenarios and examples/
make golden                     # regenerate expected outputs
go run ./hack/readmegen         # refresh the samples in this README
```

The tests fail if any of the three is stale.

## Releasing

Push a tag such as `v0.1.0`. The release workflow runs GoReleaser
(`.goreleaser.yaml`), which builds `kube-doctor` and `kubectl-doctor` for
Linux, macOS and Windows (amd64 and arm64) and publishes archives and
checksums. It then renders the Krew manifest template (`.krew.yaml`) with the
real checksums and attaches it to the release as `doctor.yaml`.

To try the release build locally: `make snapshot`.

## License

[MIT](LICENSE)
