# kube-doctor report

- **Scope:** all namespaces
- **Source:** file examples/cluster-dump.json
- **Scanned:** 27 pods, 17 deployments
- **Findings:** 17 critical, 2 warning, 0 info

| # | Severity | Resource | Problem |
|---|---|---|---|
| 1 | 🔴 Critical | `analytics/deployment/report-generator` | No replicas available (0 of 1): the application is down |
| 2 | 🔴 Critical | `analytics/pod/report-generator-74c8d9f6b-9vjxd (container generator)` | Container "generator" was OOMKilled: it hit its 256Mi memory limit |
| 3 | 🔴 Critical | `batch/pod/worker-5f7b8c9d6-tz4lq (container worker)` | Image tag "v2.31" does not exist in ghcr.io/acme/worker |
| 4 | 🔴 Critical | `billing/pod/invoicer-6b5a4c3d2-hx8mn (container invoicer)` | imagePullSecret "regcred-billing" does not exist |
| 5 | 🔴 Critical | `cache/pod/redis-7c6b5d4e3-f5g7h` | No node matches nodeSelector disktype=sdd |
| 6 | 🔴 Critical | `data/pod/postgres-0` | PersistentVolumeClaim "data-postgres-0" is not bound |
| 7 | 🔴 Critical | `ml/pod/cuda-train-5c7d6e8f9-p9x3c` | Pod does not tolerate the taint nvidia.com/gpu=present:NoSchedule on the nodes it can use |
| 8 | 🔴 Critical | `ml/pod/trainer-6d8f9b7c5-l2v6k` | Not enough free CPU and memory on the nodes the pod is allowed to use |
| 9 | 🔴 Critical | `orders/pod/notifier-5d4c3b2a1-z9x8c (container notifier)` | Secret "smtp-credentials" does not exist |
| 10 | 🔴 Critical | `orders/pod/orders-api-6f5e4d3c2-b7n4m (container api)` | ConfigMap "orders-config" has no key "DATABASE_URL" |
| 11 | 🔴 Critical | `payments/pod/ledger-8d6c5b4a3-wq7rt (container ledger)` | Registry registry.acme.io refused to serve payments/ledger without valid credentials |
| 12 | 🔴 Critical | `reporting/pod/eu-reporting-8b7c6d5e4-n4m2b` | No node satisfies the pod's required node affinity |
| 13 | 🔴 Critical | `shop/deployment/api` | No replicas available (0 of 2): the application is down |
| 14 | 🔴 Critical | `shop/pod/api-7d4b9c6f5-q8m4z (container api)` | Container "api" keeps crashing (exit code 1, 13 restarts) |
| 15 | 🔴 Critical | `web/deployment/catalog` | No replicas available (0 of 2): the application is down |
| 16 | 🔴 Critical | `web/deployment/checkout` | Rollout is stuck: 1 of 3 replicas updated, deadline of 600s exceeded |
| 17 | 🔴 Critical | `web/pod/catalog-58d7c6b9f-d7f2k (container catalog)` | Readiness probe is failing for container "catalog", so it gets no traffic |
| 18 | 🟡 Warning | `search/pod/indexer-9f8e7d6c5-k8s2j (container indexer)` | Liveness probe keeps failing and restarts container "indexer" (9 restarts) |
| 19 | 🟡 Warning | `web/pod/checkout-7f6d5c4b3-m4x7p (container checkout)` | Readiness probe is failing for container "checkout", so it gets no traffic |

## 1. No replicas available (0 of 1): the application is down

🔴 Critical · `analytics/deployment/report-generator` · `Deployment/Unavailable`

**Root cause.** None of the pods of this Deployment are available (status: CrashLoopBackOff). The pod findings below explain why.

**Evidence**

```text
Replicas: 1 desired, 1 updated, 0 ready, 0 available, 1 unavailable
Pod report-generator-74c8d9f6b-9vjxd: CrashLoopBackOff
```

**Fix.** Fix the pod problems reported below; the Deployment recovers by itself once the pods become ready.

```bash
kubectl -n analytics rollout status deployment/report-generator
```

## 2. Container "generator" was OOMKilled: it hit its 256Mi memory limit

🔴 Critical · `analytics/pod/report-generator-74c8d9f6b-9vjxd (container generator)` · `OOMKilled` · owner `Deployment/report-generator`

**Root cause.** The container tried to use more than its 256Mi memory limit, so the kernel killed it (exit code 137). Either the limit is too low for the workload, or the application leaks memory.

**Evidence**

```text
State: Waiting (CrashLoopBackOff): back-off 2m40s restarting failed container=generator pod=report-generator-74c8d9f6b-9vjxd_analytics(5e1f)
Last state: Terminated (reason OOMKilled, exit code 137)
Restart count: 6
Memory request: 128Mi, limit: 256Mi
Usage at the time of the kill: at least 256Mi (the kernel kills the container when it reaches its limit)
Event Warning BackOff (x31): Back-off restarting failed container generator in pod report-generator-74c8d9f6b-9vjxd_analytics(5e1f)
```

**Fix.** Raise the memory limit to about 384Mi (1.5x the current peak) and watch usage after the change. If usage keeps climbing to any limit, look for a memory leak instead. For JVM/Node.js apps, size the heap to ~75% of the limit.

```bash
kubectl -n analytics set resources deployment/report-generator -c generator --limits=memory=384Mi --requests=memory=128Mi
kubectl -n analytics top pod report-generator-74c8d9f6b-9vjxd --containers   # watch usage afterwards
```

```yaml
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

## 3. Image tag "v2.31" does not exist in ghcr.io/acme/worker

🔴 Critical · `batch/pod/worker-5f7b8c9d6-tz4lq (container worker)` · `ImagePull/ImageNotFound` · owner `Deployment/worker`

**Root cause.** The registry has the repository ghcr.io/acme/worker but no image with tag "v2.31". The tag is mistyped, was never pushed, or was deleted.

**Evidence**

```text
State: Waiting (ImagePullBackOff): Back-off pulling image "ghcr.io/acme/worker:v2.31"
Image: ghcr.io/acme/worker:v2.31
Event Warning Failed (x7): Failed to pull image "ghcr.io/acme/worker:v2.31": rpc error: code = NotFound desc = failed to pull and unpack image "ghcr.io/acme/worker:v2.31": failed to resolve reference "ghcr.io/acme/worker:v2.31": ghcr.io/acme/worker:v2.31: not found
```

**Fix.** Point the container at a tag that exists. List the available tags, then update the image.

```bash
crane ls ghcr.io/acme/worker   # or: skopeo list-tags docker://ghcr.io/acme/worker
kubectl -n batch set image deployment/worker worker=ghcr.io/acme/worker:<existing-tag>
```

```yaml
# kubectl -n batch edit deployment/worker
spec:
  template:
    spec:
      containers:
        - name: worker
          image: ghcr.io/acme/worker:<existing-tag>
```

## 4. imagePullSecret "regcred-billing" does not exist

🔴 Critical · `billing/pod/invoicer-6b5a4c3d2-hx8mn (container invoicer)` · `ImagePull/MissingPullSecret` · owner `Deployment/invoicer`

**Root cause.** The pod references the imagePullSecret "regcred-billing", but no such Secret exists in namespace billing, so the kubelet pulls registry.acme.io without credentials and the private registry rejects it.

**Evidence**

```text
State: Waiting (ImagePullBackOff): Back-off pulling image "registry.acme.io/billing/invoicer:1.8.3"
Image: registry.acme.io/billing/invoicer:1.8.3
Event Warning Failed (x6): Failed to pull image "registry.acme.io/billing/invoicer:1.8.3": failed to pull and unpack image "registry.acme.io/billing/invoicer:1.8.3": failed to resolve reference "registry.acme.io/billing/invoicer:1.8.3": pull access denied, repository does not exist or may require authorization: authorization failed: no basic auth credentials
Event Warning FailedToRetrieveImagePullSecret (x18): Unable to retrieve some image pull secrets (regcred-billing); attempting to pull the image may not succeed.
```

**Fix.** Create the Secret in namespace billing with credentials for registry.acme.io (Secrets are namespaced, so a copy in another namespace does not count).

```bash
kubectl -n billing create secret docker-registry regcred-billing --docker-server=registry.acme.io --docker-username=<user> --docker-password=<token>
```

## 5. No node matches nodeSelector disktype=sdd

🔴 Critical · `cache/pod/redis-7c6b5d4e3-f5g7h` · `Pending/NodeSelectorMismatch` · owner `Deployment/redis`

**Root cause.** The pod may only run on nodes labelled disktype=sdd, and none of the 5 nodes has those labels. Nodes do have disktype="ssd"; "sdd" looks like a typo. Across all 5 nodes, other blockers are: untolerated taints (2 nodes).

**Evidence**

```text
Phase: Pending for 22m, not scheduled to any node
Event Warning FailedScheduling: 0/5 nodes are available: 5 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; label disktype missing (want "sdd")
Node gpu-1: nvidia.com/gpu=present:NoSchedule; label disktype missing (want "sdd")
Node worker-1: label disktype="ssd" (want "sdd")
Node worker-2: label disktype="ssd" (want "sdd")
Node worker-3: label disktype="hdd" (want "sdd")
```

**Fix.** Fix the nodeSelector to match labels that exist (kubectl get nodes --show-labels), or label the intended nodes.

```bash
kubectl get nodes --show-labels
kubectl label node <node> disktype=sdd
```

```yaml
# kubectl -n cache edit deployment/redis
spec:
  template:
    spec:
      nodeSelector:
        disktype: <value-that-exists>   # was sdd
```

## 6. PersistentVolumeClaim "data-postgres-0" is not bound

🔴 Critical · `data/pod/postgres-0` · `Pending/UnboundPVC` · owner `StatefulSet/postgres`

**Root cause.** The PVC asks for StorageClass "fast-ssd", which does not exist, so no volume can be provisioned and the pod cannot be scheduled.

**Evidence**

```text
Phase: Pending for 25m, not scheduled to any node
Event Warning FailedScheduling: 0/5 nodes are available: pod has unbound immediate PersistentVolumeClaims. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
PVC data-postgres-0: phase Pending, storageClassName fast-ssd, requests 50Gi, accessModes [ReadWriteOnce]
Event Warning ProvisioningFailed (x102): storageclass.storage.k8s.io "fast-ssd" not found
```

**Fix.** Use an existing StorageClass name (see kubectl get storageclass). storageClassName is immutable on a PVC, so delete and recreate the claim.

```bash
kubectl get storageclass
kubectl -n data describe pvc data-postgres-0
```

```yaml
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

## 7. Pod does not tolerate the taint nvidia.com/gpu=present:NoSchedule on the nodes it can use

🔴 Critical · `ml/pod/cuda-train-5c7d6e8f9-p9x3c` · `Pending/UntoleratedTaints` · owner `Deployment/cuda-train`

**Root cause.** Taints repel pods that do not explicitly tolerate them. The only node that matches the pod's nodeSelector/affinity (gpu-1) carries the taint nvidia.com/gpu=present:NoSchedule and the pod has no matching toleration. Across all 5 nodes, other blockers are: insufficient resources (3 nodes), nodeSelector mismatch (4 nodes).

**Evidence**

```text
Phase: Pending for 15m, not scheduled to any node
Event Warning FailedScheduling: 0/5 nodes are available: 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 4 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; label accelerator missing (want "nvidia-a100")
Node gpu-1: nvidia.com/gpu=present:NoSchedule
Node worker-1: label accelerator missing (want "nvidia-a100"); insufficient cpu: pod requests 2, node has 750m free of 4 allocatable; insufficient memory: pod requests 8Gi, node has 6.2Gi free of 16Gi allocatable
Node worker-2: label accelerator missing (want "nvidia-a100"); insufficient cpu: pod requests 2, node has 1250m free of 4 allocatable; insufficient memory: pod requests 8Gi, node has 7Gi free of 16Gi allocatable
Node worker-3: label accelerator missing (want "nvidia-a100"); insufficient cpu: pod requests 2, node has 950m free of 4 allocatable; insufficient memory: pod requests 8Gi, node has 7Gi free of 16Gi allocatable
```

**Fix.** If the pod is meant to run on these dedicated nodes, add a toleration. Otherwise schedule it on nodes without the taint, or remove the taint if it was left over.

```bash
kubectl taint nodes <node> nvidia.com/gpu:NoSchedule-   # remove the taint instead
```

```yaml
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

## 8. Not enough free CPU and memory on the nodes the pod is allowed to use

🔴 Critical · `ml/pod/trainer-6d8f9b7c5-l2v6k` · `Pending/InsufficientResources` · owner `Deployment/trainer`

**Root cause.** The pod requests cpu 6 and memory 24Gi. 4 of the 5 nodes do not have that much unreserved CPU and memory, and the ones that do are ruled out: gpu-1 (nvidia.com/gpu=present:NoSchedule). Requests are reserved capacity: the scheduler adds up the requests of pods already on each node, regardless of their actual usage.

**Evidence**

```text
Phase: Pending for 40m, not scheduled to any node
Event Warning FailedScheduling: 0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 3 Insufficient cpu, 3 Insufficient memory. preemption: 0/5 nodes are available: 2 Preemption is not helpful for scheduling, 3 No preemption victims found for incoming pod.
Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; insufficient cpu: pod requests 6, node has 2 free of 2 allocatable; insufficient memory: pod requests 24Gi, node has 8Gi free of 8Gi allocatable
Node gpu-1: nvidia.com/gpu=present:NoSchedule
Node worker-1: insufficient cpu: pod requests 6, node has 750m free of 4 allocatable; insufficient memory: pod requests 24Gi, node has 6.2Gi free of 16Gi allocatable
Node worker-2: insufficient cpu: pod requests 6, node has 1250m free of 4 allocatable; insufficient memory: pod requests 24Gi, node has 7Gi free of 16Gi allocatable
Node worker-3: insufficient cpu: pod requests 6, node has 950m free of 4 allocatable; insufficient memory: pod requests 24Gi, node has 7Gi free of 16Gi allocatable
```

**Fix.** Lower the pod's requests to what it really uses, free up capacity (scale down or remove unused workloads), or add nodes / let the cluster autoscaler add them.

```bash
kubectl describe nodes | grep -A8 'Allocated resources'
kubectl top nodes
```

```yaml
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

## 9. Secret "smtp-credentials" does not exist

🔴 Critical · `orders/pod/notifier-5d4c3b2a1-z9x8c (container notifier)` · `CreateContainerConfigError/MissingSecret` · owner `Deployment/notifier`

**Root cause.** The container's environment comes from Secret "smtp-credentials", which does not exist in namespace orders, so the kubelet refuses to create the container. There is a Secret named "smtp-credential"; the reference may be a typo.

**Evidence**

```text
State: Waiting (CreateContainerConfigError): secret "smtp-credentials" not found
Event Warning Failed (x95): Error: secret "smtp-credentials" not found
Referenced by: SMTP_PASSWORD
```

**Fix.** Create the Secret in namespace orders (they are namespaced, so a copy elsewhere does not count), fix the name in the pod template, or mark the reference optional: true. The kubelet keeps retrying, so the container starts on its own once this is fixed; no restart is needed.

```bash
kubectl -n orders create secret generic smtp-credentials --from-literal=KEY=<value>
```

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: smtp-credentials
  namespace: orders
type: Opaque
stringData:
  password: "<value>"
```

## 10. ConfigMap "orders-config" has no key "DATABASE_URL"

🔴 Critical · `orders/pod/orders-api-6f5e4d3c2-b7n4m (container api)` · `CreateContainerConfigError/MissingConfigMapKey` · owner `Deployment/orders-api`

**Root cause.** The container reads key "DATABASE_URL" from ConfigMap orders/orders-config (for env var DATABASE_URL), but that key does not exist, so the kubelet refuses to create the container. The configmap has a key "DATABASE_URI", which looks like what was meant.

**Evidence**

```text
State: Waiting (CreateContainerConfigError): couldn't find key DATABASE_URL in ConfigMap orders/orders-config
Event Warning Failed (x66): Error: couldn't find key DATABASE_URL in ConfigMap orders/orders-config
Env var DATABASE_URL reads key "DATABASE_URL" from ConfigMap orders-config
ConfigMap orders-config has keys: CACHE_TTL, DATABASE_URI, LOG_LEVEL
```

**Fix.** Either fix the reference to use key "DATABASE_URI", or add key "DATABASE_URL" to the configmap. The kubelet keeps retrying, so the container starts on its own once this is fixed; no restart is needed.

```bash
kubectl -n orders patch configmap orders-config --type merge -p '{"data":{"DATABASE_URL":"<value>"}}'
```

```yaml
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

## 11. Registry registry.acme.io refused to serve payments/ledger without valid credentials

🔴 Critical · `payments/pod/ledger-8d6c5b4a3-wq7rt (container ledger)` · `ImagePull/Unauthorized` · owner `Deployment/ledger`

**Root cause.** registry.acme.io/payments/ledger:4.2.0 is a private image and the pod has no imagePullSecrets (and its ServiceAccount "default" provides none that work), so the pull is anonymous and gets rejected.

**Evidence**

```text
State: Waiting (ErrImagePull): failed to pull and unpack image "registry.acme.io/payments/ledger:4.2.0": failed to resolve reference "registry.acme.io/payments/ledger:4.2.0": failed to authorize: failed to fetch anonymous token: unexpected status from GET request to https://registry.acme.io/token?scope=repository%3Apayments%2Fledger%3Apull&service=registry.acme.io: 401 Unauthorized
Image: registry.acme.io/payments/ledger:4.2.0
Event Warning Failed (x5): Failed to pull image "registry.acme.io/payments/ledger:4.2.0": failed to pull and unpack image "registry.acme.io/payments/ledger:4.2.0": failed to resolve reference "registry.acme.io/payments/ledger:4.2.0": failed to authorize: failed to fetch anonymous token: unexpected status from GET request to https://registry.acme.io/token?scope=repository%3Apayments%2Fledger%3Apull&service=registry.acme.i...
```

**Fix.** Create a docker-registry Secret with credentials for the registry and reference it from the pod template (or attach it to the ServiceAccount).

```bash
kubectl -n payments create secret docker-registry regcred --docker-server=registry.acme.io --docker-username=<user> --docker-password=<token>
kubectl -n payments patch serviceaccount default -p '{"imagePullSecrets":[{"name":"regcred"}]}'   # alternative to editing the pod template
```

```yaml
# kubectl -n payments edit deployment/ledger
spec:
  template:
    spec:
      imagePullSecrets:
        - name: regcred
```

## 12. No node satisfies the pod's required node affinity

🔴 Critical · `reporting/pod/eu-reporting-8b7c6d5e4-n4m2b` · `Pending/NodeAffinityMismatch` · owner `Deployment/eu-reporting`

**Root cause.** requiredDuringSchedulingIgnoredDuringExecution demands topology.kubernetes.io/zone In (eu-west-1d), and none of the 5 nodes matches. Unlike preferred affinity, required affinity is a hard rule. Across all 5 nodes, other blockers are: untolerated taints (2 nodes).

**Evidence**

```text
Phase: Pending for 18m, not scheduled to any node
Event Warning FailedScheduling: 0/5 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 4 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling.
Node cp-1: node-role.kubernetes.io/control-plane:NoSchedule; does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
Node gpu-1: nvidia.com/gpu=present:NoSchedule; does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
Node worker-1: does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
Node worker-2: does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
Node worker-3: does not satisfy topology.kubernetes.io/zone In (eu-west-1d)
```

**Fix.** Correct the affinity values to labels that exist, label suitable nodes, or relax the rule to preferredDuringSchedulingIgnoredDuringExecution.

```bash
kubectl get nodes -L topology.kubernetes.io/zone,node.kubernetes.io/instance-type,kubernetes.io/arch
```

```yaml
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

## 13. No replicas available (0 of 2): the application is down

🔴 Critical · `shop/deployment/api` · `Deployment/Unavailable`

**Root cause.** None of the pods of this Deployment are available (status: CrashLoopBackOff). The pod findings below explain why.

**Evidence**

```text
Replicas: 2 desired, 2 updated, 0 ready, 0 available, 2 unavailable
Pod api-7d4b9c6f5-q8m4z: CrashLoopBackOff
Pod api-7d4b9c6f5-x2k9p: CrashLoopBackOff
```

**Fix.** Fix the pod problems reported below; the Deployment recovers by itself once the pods become ready.

```bash
kubectl -n shop rollout status deployment/api
```

## 14. Container "api" keeps crashing (exit code 1, 13 restarts)

🔴 Critical · `shop/pod/api-7d4b9c6f5-q8m4z (container api)` · `CrashLoopBackOff` · owner `Deployment/api`

Also affects: `api-7d4b9c6f5-x2k9p`

**Root cause.** The container starts and then exits: the application failed with a generic error (code 1), usually an unhandled exception or a failed startup check. Kubernetes restarts it with a growing delay (up to 5 minutes), which is what CrashLoopBackOff means. The logs show that the application cannot reach a service it depends on (a database, cache or API) and exits at startup.

**Evidence**

```text
State: Waiting (CrashLoopBackOff): back-off 5m0s restarting failed container=api pod=api-7d4b9c6f5-q8m4z_shop(0c4b)
Last state: Terminated (reason Error, exit code 1) with a 4-line termination message
Restart count: 13
Event Warning BackOff (x213): Back-off restarting failed container api in pod api-7d4b9c6f5-q8m4z_shop(0c4b)
Log lines below come from the container's termination message (the tail of the crashed run).
Log: 2026-11-05T09:58:42Z ERROR failed to connect to postgres: dial tcp 10.96.14.20:5432: connect: connection refused
```

**Last log lines**

```text
2026-11-05T09:58:41Z INFO  starting shop-api v2.14.0
2026-11-05T09:58:41Z INFO  loading config from /etc/shop/config.yaml
2026-11-05T09:58:42Z ERROR failed to connect to postgres: dial tcp 10.96.14.20:5432: connect: connection refused
2026-11-05T09:58:42Z FATAL exiting: database unavailable
```

**Fix.** Check that the dependency is running and its Service name, port and credentials in the app's configuration are right. Consider retrying with back-off at startup instead of exiting.

```bash
kubectl -n shop logs api-7d4b9c6f5-q8m4z -c api --previous --tail=50
kubectl -n shop rollout restart deployment/api   # after fixing the config
```

## 15. No replicas available (0 of 2): the application is down

🔴 Critical · `web/deployment/catalog` · `Deployment/Unavailable`

**Root cause.** None of the pods of this Deployment are available (status: Running (not ready)). The pod findings below explain why.

**Evidence**

```text
Replicas: 2 desired, 2 updated, 0 ready, 0 available, 2 unavailable
Pod catalog-58d7c6b9f-d7f2k: Running (not ready)
Pod catalog-58d7c6b9f-w3z8q: Running (not ready)
```

**Fix.** Fix the pod problems reported below; the Deployment recovers by itself once the pods become ready.

```bash
kubectl -n web rollout status deployment/catalog
```

## 16. Rollout is stuck: 1 of 3 replicas updated, deadline of 600s exceeded

🔴 Critical · `web/deployment/checkout` · `Deployment/RolloutStuck`

**Root cause.** The rollout to revision 8 made no progress for 600s, so Kubernetes marked it as failed. It does not roll back on its own: the old pods keep serving (3 available), but the new ones never become ready. Status of the new pods: Running (not ready) (the pod findings below explain why).

**Evidence**

```text
Replicas: 3 desired, 1 updated, 3 ready, 3 available, 1 unavailable
Condition Progressing=False reason=ProgressDeadlineExceeded: ReplicaSet "checkout-7f6d5c4b3" has timed out progressing.
Pod checkout-64b8c7d9e-c5v8n [old]: Running
Pod checkout-64b8c7d9e-g2h6j [old]: Running
Pod checkout-64b8c7d9e-t9r3e [old]: Running
Pod checkout-7f6d5c4b3-m4x7p [new]: Running (not ready)
```

**Fix.** Fix the problem with the new pods and apply the corrected manifest, which starts a new rollout. To restore service right away, roll back to the previous revision.

```bash
kubectl -n web rollout undo deployment/checkout
kubectl -n web rollout status deployment/checkout
kubectl -n web rollout history deployment/checkout
```

## 17. Readiness probe is failing for container "catalog", so it gets no traffic

🔴 Critical · `web/pod/catalog-58d7c6b9f-d7f2k (container catalog)` · `Probe/ReadinessFailing` · owner `Deployment/catalog`

Also affects: `catalog-58d7c6b9f-w3z8q`

**Root cause.** While the readiness probe fails, the pod is removed from Service endpoints and receives no traffic. During a rollout, it also stops the rollout from progressing. The probe is misconfigured: the probe checks port 8080, but the container listens on 3000, so it can never succeed.

**Evidence**

```text
State: Running, ready=false, restarts=0
Readiness probe: http GET :8080/ready (initialDelaySeconds=5, periodSeconds=10, timeoutSeconds=1, failureThreshold=3)
Event Warning Unhealthy (x718): Readiness probe failed: Get "http://10.244.2.31:8080/ready": dial tcp 10.244.2.31:8080: connect: connection refused
```

**Fix.** Point the probe at the port the app actually listens on (3000).

```yaml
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

## 18. Liveness probe keeps failing and restarts container "indexer" (9 restarts)

🟡 Warning · `search/pod/indexer-9f8e7d6c5-k8s2j (container indexer)` · `Probe/LivenessFailing` · owner `Deployment/indexer`

**Root cause.** Each time the liveness probe fails failureThreshold times in a row, the kubelet kills and restarts the container. The probe times out: the app takes longer than timeoutSeconds=1 to answer. This happens when the app is overloaded, CPU-throttled, or the health check does expensive work. The liveness probe starts after only 5s and there is no startupProbe, so a slow-starting app is killed before it is up.

**Evidence**

```text
State: Running, ready=true, restarts=9
Last state: Terminated (reason Error, exit code 143)
Liveness probe: http GET :9200/healthz (initialDelaySeconds=5, periodSeconds=10, timeoutSeconds=1, failureThreshold=3)
Event Warning Unhealthy (x27): Liveness probe failed: Get "http://10.244.1.17:9200/healthz": context deadline exceeded (Client.Timeout exceeded while awaiting headers)
Event Normal Killing (x9): Container indexer failed liveness probe, will be restarted
```

**Fix.** Make the health endpoint cheap, give the container more CPU if it is throttled, and raise timeoutSeconds.

```yaml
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

## 19. Readiness probe is failing for container "checkout", so it gets no traffic

🟡 Warning · `web/pod/checkout-7f6d5c4b3-m4x7p (container checkout)` · `Probe/ReadinessFailing` · owner `Deployment/checkout`

**Root cause.** While the readiness probe fails, the pod is removed from Service endpoints and receives no traffic. During a rollout, it also stops the rollout from progressing. The app answers the probe with an HTTP 5xx error: it is running, but reports itself unhealthy, usually because a dependency it checks (database, cache, downstream API) is unavailable.

**Evidence**

```text
State: Running, ready=false, restarts=0
Readiness probe: http GET :8080/healthz/ready (initialDelaySeconds=10, periodSeconds=5, timeoutSeconds=2, failureThreshold=3)
Event Warning Unhealthy (x296): Readiness probe failed: HTTP probe failed with statuscode: 503
```

**Fix.** Check the app logs for why its health endpoint fails. Readiness checks may include dependencies; liveness checks should not, or one broken dependency restarts every pod.

```bash
kubectl -n web logs checkout-7f6d5c4b3-m4x7p -c checkout --tail=50
```
