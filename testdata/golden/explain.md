# Pod analytics/report-generator-74c8d9f6b-9vjxd

| Field | Value |
|---|---|
| Status | ❌ CrashLoopBackOff |
| Phase | Running |
| Node | worker-3 |
| IP | 10.244.3.52 |
| QoS class | Burstable |
| Age | 35m |
| Owner | Deployment/report-generator |

## Conditions

| Type | Status | Reason | Message |
|---|---|---|---|
| Initialized | True |  |  |
| Ready | False | ContainersNotReady | containers with unready status: [generator] |
| ContainersReady | False | ContainersNotReady | containers with unready status: [generator] |
| PodScheduled | True |  |  |

## Containers

| Name | Image | State | Ready | Restarts | Requests | Limits |
|---|---|---|---|---|---|---|
| generator | `ghcr.io/acme/report-generator:3.2.0` | Waiting: CrashLoopBackOff (back-off 2m40s restarting failed container=generator pod=report-generator-74c8d9f6b-9vjxd_analytics(5e1f)) | false | 6 | cpu=250m,memory=128Mi | cpu=500m,memory=256Mi |

**generator**

- Last state: Terminated: OOMKilled, exit code 137, 2m ago

## Events

| Age | Type | Reason | Count | Message |
|---|---|---|---|---|
| 40s | Warning | BackOff | 31 | Back-off restarting failed container generator in pod report-generator-74c8d9f6b-9vjxd_analytics(5e1f) |

## Diagnosis

### 1. Container "generator" was OOMKilled: it hit its 256Mi memory limit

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
