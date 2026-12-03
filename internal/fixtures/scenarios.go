package fixtures

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Scenario is one failure mode, on top of a shared healthy baseline cluster.
type Scenario struct {
	Name        string
	Description string
	// Namespace holds the scenario's own objects.
	Namespace string
	Objects   []runtime.Object
}

const (
	minute = time.Minute
	hour   = time.Hour
	day    = 24 * time.Hour
)

const controlPlaneTaintMsg = "{node-role.kubernetes.io/control-plane: }"

// Baseline is a healthy five-node cluster: one control-plane node, three
// workers, and one tainted GPU node, with system and app pods using part of
// the workers' capacity.
func Baseline() []runtime.Object {
	nodes := []runtime.Object{
		node("cp-1", "2", "8Gi", map[string]string{"node-role.kubernetes.io/control-plane": "", "topology.kubernetes.io/zone": "eu-west-1a", "node.kubernetes.io/instance-type": "m6i.large"},
			corev1.Taint{Key: "node-role.kubernetes.io/control-plane", Effect: corev1.TaintEffectNoSchedule}),
		node("worker-1", "4", "16Gi", map[string]string{"disktype": "ssd", "topology.kubernetes.io/zone": "eu-west-1a", "node.kubernetes.io/instance-type": "m6i.xlarge"}),
		node("worker-2", "4", "16Gi", map[string]string{"disktype": "ssd", "topology.kubernetes.io/zone": "eu-west-1b", "node.kubernetes.io/instance-type": "m6i.xlarge"}),
		node("worker-3", "4", "16Gi", map[string]string{"disktype": "hdd", "topology.kubernetes.io/zone": "eu-west-1c", "node.kubernetes.io/instance-type": "m6i.xlarge"}),
		node("gpu-1", "8", "64Gi", map[string]string{"accelerator": "nvidia-a100", "topology.kubernetes.io/zone": "eu-west-1a", "node.kubernetes.io/instance-type": "p4d.2xlarge"},
			corev1.Taint{Key: "nvidia.com/gpu", Value: "present", Effect: corev1.TaintEffectNoSchedule}),
	}
	// Give the GPU node its extended resource.
	gpu := nodes[4].(*corev1.Node)
	gpu.Status.Capacity["nvidia.com/gpu"] = q("4")
	gpu.Status.Allocatable["nvidia.com/gpu"] = q("4")

	objs := nodes
	for i, w := range []string{"worker-1", "worker-2"} {
		name := fmt.Sprintf("coredns-5d78c9869d-%s", []string{"7xk2p", "m9wq4"}[i])
		img := "registry.k8s.io/coredns/coredns:v1.11.3"
		objs = append(objs, newPod("kube-system", name, 90*day).
			ownedBy("coredns", "5d78c9869d").
			container(withResources(container("coredns", img), rl("cpu", "100m", "memory", "70Mi"), rl("memory", "170Mi"))).
			scheduled(w, fmt.Sprintf("10.244.%d.2", i+1)).
			status(running("coredns", img, 90*day, true, 0)).build())
	}
	objs = append(objs, deployment("kube-system", "coredns", 2, "registry.k8s.io/coredns/coredns:v1.11.3", deployStatus{updated: 2, ready: 2, available: 2}))

	// "warehouse" reserves 2 CPU / 8Gi on every worker.
	img := "ghcr.io/acme/warehouse:7.1.0"
	for i, w := range []string{"worker-1", "worker-2", "worker-3"} {
		name := "warehouse-6c9d8b7f5-" + []string{"b2n7x", "h4k9z", "r8t2w"}[i]
		objs = append(objs, newPod("default", name, 12*day).
			ownedBy("warehouse", "6c9d8b7f5").
			container(withResources(container("warehouse", img), rl("cpu", "2", "memory", "8Gi"), rl("cpu", "2", "memory", "8Gi"))).
			scheduled(w, fmt.Sprintf("10.244.%d.10", i+1)).
			status(running("warehouse", img, 12*day, true, 0)).build())
	}
	objs = append(objs, deployment("default", "warehouse", 3, img, deployStatus{updated: 3, ready: 3, available: 3}))

	img = "ghcr.io/acme/hello:1.0.0"
	for i, w := range []string{"worker-1", "worker-2"} {
		name := "hello-7b9f6c5d4-" + []string{"k3m8v", "p6q2s"}[i]
		objs = append(objs, newPod("default", name, 3*day).
			ownedBy("hello", "7b9f6c5d4").
			container(withPort(withResources(container("hello", img), rl("cpu", "50m", "memory", "64Mi"), rl("memory", "128Mi")), "http", 8080)).
			scheduled(w, fmt.Sprintf("10.244.%d.11", i+1)).
			status(running("hello", img, 3*day, true, 0)).build())
	}
	objs = append(objs, deployment("default", "hello", 2, img, deployStatus{updated: 2, ready: 2, available: 2}))
	return objs
}

// Scenarios returns every failure scenario.
func Scenarios() []Scenario {
	return []Scenario{
		crashLoop(),
		imagePullBadTag(),
		imagePullPrivate(),
		imagePullMissingSecret(),
		oomKilled(),
		pendingResources(),
		pendingTaints(),
		pendingNodeSelector(),
		pendingAffinity(),
		pendingPVC(),
		probeReadiness(),
		probeLiveness(),
		configMapKey(),
		secretMissing(),
		rolloutStuck(),
		{Name: "healthy", Description: "Healthy cluster with nothing to report", Namespace: "default"},
	}
}

func crashLoop() Scenario {
	const ns, img = "shop", "ghcr.io/acme/shop-api:2.14.0"
	logs := `2026-11-05T09:58:41Z INFO  starting shop-api v2.14.0
2026-11-05T09:58:41Z INFO  loading config from /etc/shop/config.yaml
2026-11-05T09:58:42Z ERROR failed to connect to postgres: dial tcp 10.96.14.20:5432: connect: connection refused
2026-11-05T09:58:42Z FATAL exiting: database unavailable`
	var objs []runtime.Object
	for i, suffix := range []string{"x2k9p", "q8m4z"} {
		c := withPort(withResources(container("api", img), rl("cpu", "200m", "memory", "256Mi"), rl("memory", "512Mi")), "http", 8080)
		c.TerminationMessagePolicy = corev1.TerminationMessageFallbackToLogsOnError
		cs := withLast(waiting("api", img, "CrashLoopBackOff", "back-off 5m0s restarting failed container=api pod=api-7d4b9c6f5-"+suffix+"_shop(0c4b)", int32(14-i)),
			"Error", 1, 70*time.Second, logs+"\n")
		p := newPod(ns, "api-7d4b9c6f5-"+suffix, 50*minute).ownedBy("api", "7d4b9c6f5").container(c).
			scheduled([]string{"worker-1", "worker-2"}[i], fmt.Sprintf("10.244.%d.40", i+1)).status(cs).build()
		objs = append(objs, p,
			event(p, "spec.containers{api}", "Normal", "Pulled", fmt.Sprintf("Container image %q already present on machine", img), int32(15-i), 50*minute, 70*time.Second),
			event(p, "spec.containers{api}", "Warning", "BackOff", "Back-off restarting failed container api in pod api-7d4b9c6f5-"+suffix+"_shop(0c4b)", int32(220-i*7), 48*minute, 20*time.Second),
		)
	}
	objs = append(objs, deployment(ns, "api", 2, img, deployStatus{updated: 2, ready: 0, available: 0}))
	return Scenario{Name: "crashloop", Namespace: ns, Description: "CrashLoopBackOff: the app exits with code 1 because its database is unreachable", Objects: objs}
}

func imagePullBadTag() Scenario {
	const ns, img = "batch", "ghcr.io/acme/worker:v2.31"
	p := newPod(ns, "worker-5f7b8c9d6-tz4lq", 12*minute).ownedBy("worker", "5f7b8c9d6").
		container(withResources(container("worker", img), rl("cpu", "500m", "memory", "512Mi"), rl("memory", "1Gi"))).
		scheduled("worker-3", "10.244.3.21").
		status(waiting("worker", img, "ImagePullBackOff", fmt.Sprintf("Back-off pulling image %q", img), 0)).build()
	cpath := "spec.containers{worker}"
	return Scenario{Name: "imagepull-badtag", Namespace: ns, Description: "ImagePullBackOff: the image tag does not exist", Objects: []runtime.Object{
		p,
		event(p, cpath, "Normal", "Pulling", fmt.Sprintf("Pulling image %q", img), 7, 12*minute, 2*minute),
		event(p, cpath, "Warning", "Failed", fmt.Sprintf("Failed to pull image %q: rpc error: code = NotFound desc = failed to pull and unpack image %q: failed to resolve reference %q: %s: not found", img, img, img, img), 7, 12*minute, 2*minute),
		event(p, cpath, "Warning", "Failed", "Error: ErrImagePull", 7, 12*minute, 2*minute),
		event(p, cpath, "Normal", "BackOff", fmt.Sprintf("Back-off pulling image %q", img), 41, 12*minute, 30*time.Second),
		event(p, cpath, "Warning", "Failed", "Error: ImagePullBackOff", 41, 12*minute, 30*time.Second),
		deployment(ns, "worker", 1, img, deployStatus{updated: 1, progressing: progressingCond("ReplicaSetUpdated", "worker-5f7b8c9d6", 12*minute)}),
	}}
}

func imagePullPrivate() Scenario {
	const ns, img = "payments", "registry.acme.io/payments/ledger:4.2.0"
	p := newPod(ns, "ledger-8d6c5b4a3-wq7rt", 6*minute).ownedBy("ledger", "8d6c5b4a3").
		container(withResources(container("ledger", img), rl("cpu", "250m", "memory", "256Mi"), rl("memory", "512Mi"))).
		scheduled("worker-1", "10.244.1.33").
		status(waiting("ledger", img, "ErrImagePull", "failed to pull and unpack image \""+img+"\": failed to resolve reference \""+img+"\": failed to authorize: failed to fetch anonymous token: unexpected status from GET request to https://registry.acme.io/token?scope=repository%3Apayments%2Fledger%3Apull&service=registry.acme.io: 401 Unauthorized", 0)).build()
	cpath := "spec.containers{ledger}"
	return Scenario{Name: "imagepull-private", Namespace: ns, Description: "ErrImagePull: private registry, no imagePullSecrets", Objects: []runtime.Object{
		p,
		event(p, cpath, "Normal", "Pulling", fmt.Sprintf("Pulling image %q", img), 5, 6*minute, 40*time.Second),
		event(p, cpath, "Warning", "Failed", fmt.Sprintf("Failed to pull image %q: failed to pull and unpack image %q: failed to resolve reference %q: failed to authorize: failed to fetch anonymous token: unexpected status from GET request to https://registry.acme.io/token?scope=repository%%3Apayments%%2Fledger%%3Apull&service=registry.acme.io: 401 Unauthorized", img, img, img), 5, 6*minute, 40*time.Second),
		event(p, cpath, "Warning", "Failed", "Error: ErrImagePull", 5, 6*minute, 40*time.Second),
		deployment(ns, "ledger", 1, img, deployStatus{updated: 1, progressing: progressingCond("ReplicaSetUpdated", "ledger-8d6c5b4a3", 6*minute)}),
	}}
}

func imagePullMissingSecret() Scenario {
	const ns, img = "billing", "registry.acme.io/billing/invoicer:1.8.3"
	p := newPod(ns, "invoicer-6b5a4c3d2-hx8mn", 9*minute).ownedBy("invoicer", "6b5a4c3d2").
		container(withResources(container("invoicer", img), rl("cpu", "100m", "memory", "128Mi"), rl("memory", "256Mi"))).
		spec(func(s *corev1.PodSpec) { s.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "regcred-billing"}} }).
		scheduled("worker-2", "10.244.2.44").
		status(waiting("invoicer", img, "ImagePullBackOff", fmt.Sprintf("Back-off pulling image %q", img), 0)).build()
	cpath := "spec.containers{invoicer}"
	return Scenario{Name: "imagepull-missing-secret", Namespace: ns, Description: "ImagePullBackOff: the referenced imagePullSecret does not exist", Objects: []runtime.Object{
		p,
		event(p, "", "Warning", "FailedToRetrieveImagePullSecret", "Unable to retrieve some image pull secrets (regcred-billing); attempting to pull the image may not succeed.", 18, 9*minute, 30*time.Second),
		event(p, cpath, "Warning", "Failed", fmt.Sprintf("Failed to pull image %q: failed to pull and unpack image %q: failed to resolve reference %q: pull access denied, repository does not exist or may require authorization: authorization failed: no basic auth credentials", img, img, img), 6, 9*minute, time.Minute),
		event(p, cpath, "Warning", "Failed", "Error: ImagePullBackOff", 30, 9*minute, 30*time.Second),
		deployment(ns, "invoicer", 1, img, deployStatus{updated: 1, progressing: progressingCond("ReplicaSetUpdated", "invoicer-6b5a4c3d2", 9*minute)}),
	}}
}

func oomKilled() Scenario {
	const ns, img = "analytics", "ghcr.io/acme/report-generator:3.2.0"
	cs := withLast(waiting("generator", img, "CrashLoopBackOff", "back-off 2m40s restarting failed container=generator pod=report-generator-74c8d9f6b-9vjxd_analytics(5e1f)", 6),
		"OOMKilled", 137, 2*minute, "")
	p := newPod(ns, "report-generator-74c8d9f6b-9vjxd", 35*minute).ownedBy("report-generator", "74c8d9f6b").
		container(withResources(container("generator", img), rl("cpu", "250m", "memory", "128Mi"), rl("cpu", "500m", "memory", "256Mi"))).
		scheduled("worker-3", "10.244.3.52").status(cs).build()
	return Scenario{Name: "oomkilled", Namespace: ns, Description: "OOMKilled: the container exceeds its 256Mi memory limit", Objects: []runtime.Object{
		p,
		event(p, "spec.containers{generator}", "Warning", "BackOff", "Back-off restarting failed container generator in pod report-generator-74c8d9f6b-9vjxd_analytics(5e1f)", 31, 30*minute, 40*time.Second),
		deployment(ns, "report-generator", 1, img, deployStatus{updated: 1}),
	}}
}

func pendingPod(ns, name, deploy, hash string, c corev1.Container, msg string, age time.Duration, spec func(*corev1.PodSpec)) (*corev1.Pod, *corev1.Event) {
	b := newPod(ns, name, age).ownedBy(deploy, hash).container(c).unschedulable(msg)
	if spec != nil {
		b.spec(spec)
	}
	p := b.build()
	p.Status.QOSClass = corev1.PodQOSGuaranteed
	return p, event(p, "", "Warning", "FailedScheduling", msg, 0, age, 2*minute)
}

func pendingResources() Scenario {
	const ns, img = "ml", "ghcr.io/acme/trainer:0.9.0"
	msg := "0/5 nodes are available: 1 node(s) had untolerated taint " + controlPlaneTaintMsg + ", 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 3 Insufficient cpu, 3 Insufficient memory. preemption: 0/5 nodes are available: 2 Preemption is not helpful for scheduling, 3 No preemption victims found for incoming pod."
	p, ev := pendingPod(ns, "trainer-6d8f9b7c5-l2v6k", "trainer", "6d8f9b7c5",
		withResources(container("trainer", img), rl("cpu", "6", "memory", "24Gi"), rl("cpu", "6", "memory", "24Gi")), msg, 40*minute, nil)
	return Scenario{Name: "pending-resources", Namespace: ns, Description: "Pending: no node has enough free CPU and memory", Objects: []runtime.Object{
		p, ev, deployment(ns, "trainer", 1, img, deployStatus{progressing: progressingCond("ReplicaSetUpdated", "trainer-6d8f9b7c5", 40*minute)}),
	}}
}

func pendingTaints() Scenario {
	const ns, img = "ml", "ghcr.io/acme/cuda-train:12.4"
	msg := "0/5 nodes are available: 1 node(s) had untolerated taint {nvidia.com/gpu: present}, 4 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling."
	p, ev := pendingPod(ns, "cuda-train-5c7d6e8f9-p9x3c", "cuda-train", "5c7d6e8f9",
		withResources(container("cuda-train", img), rl("cpu", "2", "memory", "8Gi", "nvidia.com/gpu", "1"), rl("cpu", "2", "memory", "8Gi", "nvidia.com/gpu", "1")), msg, 15*minute,
		func(s *corev1.PodSpec) { s.NodeSelector = map[string]string{"accelerator": "nvidia-a100"} })
	return Scenario{Name: "pending-taints", Namespace: ns, Description: "Pending: the only matching node is tainted and the pod has no toleration", Objects: []runtime.Object{
		p, ev, deployment(ns, "cuda-train", 1, img, deployStatus{progressing: progressingCond("ReplicaSetUpdated", "cuda-train-5c7d6e8f9", 15*minute)}),
	}}
}

func pendingNodeSelector() Scenario {
	const ns, img = "cache", "redis:7.4.1"
	msg := "0/5 nodes are available: 5 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling."
	p, ev := pendingPod(ns, "redis-7c6b5d4e3-f5g7h", "redis", "7c6b5d4e3",
		withResources(container("redis", img), rl("cpu", "250m", "memory", "1Gi"), rl("cpu", "250m", "memory", "1Gi")), msg, 22*minute,
		func(s *corev1.PodSpec) { s.NodeSelector = map[string]string{"disktype": "sdd"} })
	return Scenario{Name: "pending-nodeselector", Namespace: ns, Description: "Pending: nodeSelector has a typo and matches no node", Objects: []runtime.Object{
		p, ev, deployment(ns, "redis", 1, img, deployStatus{progressing: progressingCond("ReplicaSetUpdated", "redis-7c6b5d4e3", 22*minute)}),
	}}
}

func pendingAffinity() Scenario {
	const ns, img = "reporting", "ghcr.io/acme/eu-reporting:1.3.0"
	msg := "0/5 nodes are available: 1 node(s) had untolerated taint " + controlPlaneTaintMsg + ", 4 node(s) didn't match Pod's node affinity/selector. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling."
	p, ev := pendingPod(ns, "eu-reporting-8b7c6d5e4-n4m2b", "eu-reporting", "8b7c6d5e4",
		withResources(container("eu-reporting", img), rl("cpu", "100m", "memory", "256Mi"), rl("cpu", "100m", "memory", "256Mi")), msg, 18*minute,
		func(s *corev1.PodSpec) {
			s.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
					MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "topology.kubernetes.io/zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"eu-west-1d"}}},
				}}},
			}}
		})
	return Scenario{Name: "pending-affinity", Namespace: ns, Description: "Pending: required node affinity asks for a zone with no nodes", Objects: []runtime.Object{
		p, ev, deployment(ns, "eu-reporting", 1, img, deployStatus{progressing: progressingCond("ReplicaSetUpdated", "eu-reporting-8b7c6d5e4", 18*minute)}),
	}}
}

func pendingPVC() Scenario {
	const ns, img = "data", "postgres:16.4"
	claim := pvc(ns, "data-postgres-0", "fast-ssd", "50Gi", corev1.ClaimPending)
	msg := "0/5 nodes are available: pod has unbound immediate PersistentVolumeClaims. preemption: 0/5 nodes are available: 5 Preemption is not helpful for scheduling."
	b := newPod(ns, "postgres-0", 25*minute).
		ownedByKind("StatefulSet", "postgres", map[string]string{"app": "postgres", "statefulset.kubernetes.io/pod-name": "postgres-0"}).
		container(withPort(withResources(container("postgres", img), rl("cpu", "500m", "memory", "1Gi"), rl("memory", "2Gi")), "postgres", 5432)).
		spec(func(s *corev1.PodSpec) {
			s.Volumes = []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-postgres-0"}}}}
			s.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "data", MountPath: "/var/lib/postgresql/data"}}
		}).unschedulable(msg)
	p := b.build()
	return Scenario{Name: "pending-pvc", Namespace: ns, Description: "Pending: the pod's PVC cannot bind because its StorageClass does not exist", Objects: []runtime.Object{
		p,
		event(p, "", "Warning", "FailedScheduling", msg, 0, 25*minute, 3*minute),
		claim,
		event(claim, "", "Warning", "ProvisioningFailed", `storageclass.storage.k8s.io "fast-ssd" not found`, 102, 25*minute, 15*time.Second),
	}}
}

func probeReadiness() Scenario {
	const ns, img = "web", "ghcr.io/acme/catalog:3.0.2"
	var objs []runtime.Object
	for i, suffix := range []string{"d7f2k", "w3z8q"} {
		c := withPort(withResources(container("catalog", img), rl("cpu", "100m", "memory", "128Mi"), rl("memory", "256Mi")), "http", 3000)
		c.ReadinessProbe = httpProbe("/ready", 8080, 5, 10, 1, 3)
		ip := fmt.Sprintf("10.244.%d.31", i+2)
		p := newPod(ns, "catalog-58d7c6b9f-"+suffix, 2*hour).ownedBy("catalog", "58d7c6b9f").container(c).
			scheduled([]string{"worker-2", "worker-3"}[i], ip).
			status(running("catalog", img, 2*hour, false, 0)).build()
		objs = append(objs, p, event(p, "spec.containers{catalog}", "Warning", "Unhealthy",
			fmt.Sprintf("Readiness probe failed: Get \"http://%s:8080/ready\": dial tcp %s:8080: connect: connection refused", ip, ip), int32(718-i*3), 2*hour, 8*time.Second))
	}
	objs = append(objs, deployment(ns, "catalog", 2, img, deployStatus{updated: 2, ready: 0, available: 0}))
	return Scenario{Name: "probe-readiness", Namespace: ns, Description: "Readiness probe checks port 8080 but the app listens on 3000", Objects: objs}
}

func probeLiveness() Scenario {
	const ns, img = "search", "ghcr.io/acme/indexer:5.0.1"
	c := withPort(withResources(container("indexer", img), rl("cpu", "500m", "memory", "1Gi"), rl("cpu", "500m", "memory", "1Gi")), "http", 9200)
	c.LivenessProbe = httpProbe("/healthz", 9200, 5, 10, 1, 3)
	ip := "10.244.1.17"
	cs := withLast(running("indexer", img, 40*time.Second, true, 9), "Error", 143, 45*time.Second, "")
	p := newPod(ns, "indexer-9f8e7d6c5-k8s2j", 3*hour).ownedBy("indexer", "9f8e7d6c5").container(c).
		scheduled("worker-1", ip).status(cs).build()
	p.Status.QOSClass = corev1.PodQOSGuaranteed
	cpath := "spec.containers{indexer}"
	return Scenario{Name: "probe-liveness", Namespace: ns, Description: "Liveness probe times out and keeps restarting the container", Objects: []runtime.Object{
		p,
		event(p, cpath, "Warning", "Unhealthy", fmt.Sprintf("Liveness probe failed: Get \"http://%s:9200/healthz\": context deadline exceeded (Client.Timeout exceeded while awaiting headers)", ip), 27, 3*hour, 50*time.Second),
		event(p, cpath, "Normal", "Killing", "Container indexer failed liveness probe, will be restarted", 9, 3*hour, 46*time.Second),
		deployment(ns, "indexer", 1, img, deployStatus{updated: 1, ready: 1, available: 1}),
	}}
}

func configMapKey() Scenario {
	const ns, img = "orders", "ghcr.io/acme/orders-api:1.12.0"
	c := withResources(container("api", img), rl("cpu", "100m", "memory", "256Mi"), rl("memory", "512Mi"))
	c.Env = []corev1.EnvVar{
		{Name: "LOG_LEVEL", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "orders-config"}, Key: "LOG_LEVEL"}}},
		{Name: "DATABASE_URL", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "orders-config"}, Key: "DATABASE_URL"}}},
	}
	msg := "couldn't find key DATABASE_URL in ConfigMap orders/orders-config"
	p := newPod(ns, "orders-api-6f5e4d3c2-b7n4m", 14*minute).ownedBy("orders-api", "6f5e4d3c2").container(c).
		scheduled("worker-2", "10.244.2.61").
		status(waiting("api", img, "CreateContainerConfigError", msg, 0)).build()
	return Scenario{Name: "configmap-key", Namespace: ns, Description: "CreateContainerConfigError: env var reads a ConfigMap key that does not exist", Objects: []runtime.Object{
		p,
		event(p, "spec.containers{api}", "Warning", "Failed", "Error: "+msg, 66, 14*minute, 25*time.Second),
		deployment(ns, "orders-api", 1, img, deployStatus{updated: 1, progressing: progressingCond("ReplicaSetUpdated", "orders-api-6f5e4d3c2", 14*minute)}),
		configMap(ns, "orders-config", map[string]string{"DATABASE_URI": "postgres://orders-db:5432/orders", "LOG_LEVEL": "info", "CACHE_TTL": "300s"}),
	}}
}

func secretMissing() Scenario {
	const ns, img = "orders", "ghcr.io/acme/notifier:2.0.4"
	c := withResources(container("notifier", img), rl("cpu", "50m", "memory", "64Mi"), rl("memory", "128Mi"))
	c.Env = []corev1.EnvVar{
		{Name: "SMTP_HOST", Value: "smtp.acme.io"},
		{Name: "SMTP_PASSWORD", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "smtp-credentials"}, Key: "password"}}},
	}
	msg := `secret "smtp-credentials" not found`
	p := newPod(ns, "notifier-5d4c3b2a1-z9x8c", 20*minute).ownedBy("notifier", "5d4c3b2a1").container(c).
		scheduled("worker-1", "10.244.1.62").
		status(waiting("notifier", img, "CreateContainerConfigError", msg, 0)).build()
	return Scenario{Name: "secret-missing", Namespace: ns, Description: "CreateContainerConfigError: env var reads a Secret that does not exist", Objects: []runtime.Object{
		p,
		event(p, "spec.containers{notifier}", "Warning", "Failed", "Error: "+msg, 95, 20*minute, 15*time.Second),
		deployment(ns, "notifier", 1, img, deployStatus{updated: 1, progressing: progressingCond("ReplicaSetUpdated", "notifier-5d4c3b2a1", 20*minute)}),
		secret(ns, "smtp-credential", "username", "password"),
	}}
}

func rolloutStuck() Scenario {
	const ns = "web"
	oldImg, newImg := "ghcr.io/acme/checkout:4.6.1", "ghcr.io/acme/checkout:4.7.0"
	d := deployment(ns, "checkout", 3, newImg, deployStatus{
		replicas: 4, updated: 1, ready: 3, available: 3, revision: "8",
		progressing: progressingCond("ProgressDeadlineExceeded", "checkout-7f6d5c4b3", 15*minute),
	})
	d.Spec.Template.Spec.Containers[0].ReadinessProbe = httpProbe("/healthz/ready", 8080, 10, 5, 2, 3)
	objs := []runtime.Object{d,
		replicaSet(d, "7f6d5c4b3", "8", 1, 0, 25*minute),
		replicaSet(d, "64b8c7d9e", "7", 3, 3, 6*day),
	}
	mk := func(name, hash, img string, node string, ip string, ready bool, age time.Duration) *corev1.Pod {
		c := withPort(withResources(container("checkout", img), rl("cpu", "100m", "memory", "128Mi"), rl("memory", "256Mi")), "http", 8080)
		c.ReadinessProbe = httpProbe("/healthz/ready", 8080, 10, 5, 2, 3)
		return newPod(ns, name, age).ownedBy("checkout", hash).container(c).scheduled(node, ip).
			status(running("checkout", img, age, ready, 0)).build()
	}
	for i, s := range []string{"c5v8n", "g2h6j", "t9r3e"} {
		objs = append(objs, mk("checkout-64b8c7d9e-"+s, "64b8c7d9e", oldImg, []string{"worker-1", "worker-2", "worker-3"}[i], fmt.Sprintf("10.244.%d.70", i+1), true, 6*day))
	}
	newPod := mk("checkout-7f6d5c4b3-m4x7p", "7f6d5c4b3", newImg, "worker-3", "10.244.3.71", false, 25*minute)
	objs = append(objs, newPod,
		event(newPod, "spec.containers{checkout}", "Warning", "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 503", 296, 24*minute, 4*time.Second),
		event(d, "", "Normal", "ScalingReplicaSet", "Scaled up replica set checkout-7f6d5c4b3 to 1", 1, 25*minute, 25*minute),
	)
	return Scenario{Name: "rollout-stuck", Namespace: ns, Description: "Deployment rollout stuck: new pods never become ready (HTTP 503)", Objects: objs}
}

// ---- encoding ----

func kindOrder(o runtime.Object) int {
	switch o.(type) {
	case *corev1.Pod:
		return 0
	case *corev1.Event:
		return 1
	}
	switch o.GetObjectKind().GroupVersionKind().Kind {
	case "Deployment":
		return 2
	case "ReplicaSet":
		return 3
	case "Node":
		return 4
	case "PersistentVolumeClaim":
		return 5
	case "ConfigMap":
		return 6
	case "Secret":
		return 7
	}
	return 9
}

// Encode renders objects as a `kubectl get -o json` List.
func Encode(objs []runtime.Object) ([]byte, error) {
	sorted := append([]runtime.Object(nil), objs...)
	sort.SliceStable(sorted, func(i, j int) bool { return kindOrder(sorted[i]) < kindOrder(sorted[j]) })
	items := make([]json.RawMessage, 0, len(sorted))
	for _, o := range sorted {
		b, err := json.Marshal(o)
		if err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	list := map[string]any{
		"apiVersion": "v1",
		"kind":       "List",
		"items":      items,
		"metadata":   map[string]string{"resourceVersion": ""},
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "    "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// ScenarioFile returns the JSON for one scenario including the baseline.
func ScenarioFile(s Scenario) ([]byte, error) {
	return Encode(append(Baseline(), s.Objects...))
}

// CombinedFile returns one dump holding the baseline and every scenario.
func CombinedFile(all []Scenario) ([]byte, error) {
	objs := Baseline()
	seen := map[string]bool{}
	for _, s := range all {
		for _, o := range s.Objects {
			key := fmt.Sprintf("%T/%s", o, objectKey(o))
			if seen[key] {
				continue
			}
			seen[key] = true
			objs = append(objs, o)
		}
	}
	return Encode(objs)
}

func objectKey(o runtime.Object) string {
	if m, ok := o.(interface {
		GetNamespace() string
		GetName() string
	}); ok {
		return m.GetNamespace() + "/" + m.GetName()
	}
	return ""
}
