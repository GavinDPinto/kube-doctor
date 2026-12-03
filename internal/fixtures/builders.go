// Package fixtures builds the cluster states used by kube-doctor's tests,
// examples and README. `go run ./hack/genfixtures` writes them as JSON, in
// the same format as `kubectl get ... -o json`, to testdata/scenarios and
// examples/. Tests read the JSON files, not these builders.
package fixtures

import (
	"fmt"
	"hash/fnv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Now is the reference time of every fixture. Set KUBE_DOCTOR_NOW to this
// value to reproduce the README output.
var Now = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

func ago(d time.Duration) metav1.Time { return metav1.NewTime(Now.Add(-d)) }

// uid derives a stable UID from the object's identity so regenerated
// fixtures do not change.
func uid(kind, ns, name string) types.UID {
	h := fnv.New64a()
	h.Write([]byte(kind + "/" + ns + "/" + name))
	v := h.Sum64()
	return types.UID(fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", uint32(v>>32), uint16(v>>16), uint16(v)&0xfff, uint16(v>>4)&0xfff, v&0xffffffffffff))
}

func meta(kind, ns, name string, age time.Duration) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: ns, UID: uid(kind, ns, name), CreationTimestamp: ago(age)}
}

func typeMeta(apiVersion, kind string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: apiVersion, Kind: kind}
}

func q(s string) resource.Quantity { return resource.MustParse(s) }

func rl(kv ...string) corev1.ResourceList {
	out := corev1.ResourceList{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[corev1.ResourceName(kv[i])] = q(kv[i+1])
	}
	return out
}

func ptr[T any](v T) *T { return &v }

// ---- nodes ----

func node(name string, cpu, mem string, labels map[string]string, taints ...corev1.Taint) *corev1.Node {
	l := map[string]string{
		"kubernetes.io/hostname": name,
		"kubernetes.io/os":       "linux",
		"kubernetes.io/arch":     "amd64",
	}
	for k, v := range labels {
		l[k] = v
	}
	n := &corev1.Node{
		TypeMeta:   typeMeta("v1", "Node"),
		ObjectMeta: meta("Node", "", name, 90*24*time.Hour),
		Spec:       corev1.NodeSpec{Taints: taints},
		Status: corev1.NodeStatus{
			Capacity:    rl("cpu", cpu, "memory", mem, "pods", "110"),
			Allocatable: rl("cpu", cpu, "memory", mem, "pods", "110"),
			Conditions: []corev1.NodeCondition{{
				Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "KubeletReady",
				Message: "kubelet is posting ready status", LastTransitionTime: ago(90 * 24 * time.Hour),
			}},
		},
	}
	n.Labels = l
	return n
}

// ---- pods ----

type podBuilder struct{ p *corev1.Pod }

func newPod(ns, name string, age time.Duration) *podBuilder {
	return &podBuilder{p: &corev1.Pod{
		TypeMeta:   typeMeta("v1", "Pod"),
		ObjectMeta: meta("Pod", ns, name, age),
		Spec: corev1.PodSpec{
			RestartPolicy:      corev1.RestartPolicyAlways,
			ServiceAccountName: "default",
			SchedulerName:      corev1.DefaultSchedulerName,
		},
		Status: corev1.PodStatus{QOSClass: corev1.PodQOSBurstable},
	}}
}

// ownedBy marks the pod as created by a Deployment's ReplicaSet.
func (b *podBuilder) ownedBy(deploy, hash string) *podBuilder {
	b.p.Labels = map[string]string{"app": deploy, "pod-template-hash": hash}
	b.p.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "apps/v1", Kind: "ReplicaSet", Name: deploy + "-" + hash,
		UID: types.UID("rs-" + deploy + "-" + hash), Controller: ptr(true), BlockOwnerDeletion: ptr(true),
	}}
	return b
}

func (b *podBuilder) ownedByKind(kind, name string, labels map[string]string) *podBuilder {
	b.p.Labels = labels
	b.p.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "apps/v1", Kind: kind, Name: name, UID: types.UID(kind + "-" + name), Controller: ptr(true), BlockOwnerDeletion: ptr(true),
	}}
	return b
}

func (b *podBuilder) container(c corev1.Container) *podBuilder {
	if c.TerminationMessagePolicy == "" {
		c.TerminationMessagePolicy = corev1.TerminationMessageReadFile
	}
	if c.ImagePullPolicy == "" {
		c.ImagePullPolicy = corev1.PullIfNotPresent
	}
	b.p.Spec.Containers = append(b.p.Spec.Containers, c)
	return b
}

func (b *podBuilder) spec(f func(s *corev1.PodSpec)) *podBuilder { f(&b.p.Spec); return b }

// scheduled places the pod on a node and marks it Running.
func (b *podBuilder) scheduled(nodeName, ip string) *podBuilder {
	b.p.Spec.NodeName = nodeName
	b.p.Status.Phase = corev1.PodRunning
	b.p.Status.HostIP = "10.0.1." + fmt.Sprint(len(nodeName))
	b.p.Status.PodIP = ip
	b.p.Status.StartTime = ptr(b.p.CreationTimestamp)
	return b
}

func (b *podBuilder) status(cs ...corev1.ContainerStatus) *podBuilder {
	b.p.Status.ContainerStatuses = append(b.p.Status.ContainerStatuses, cs...)
	ready := corev1.ConditionTrue
	for _, c := range b.p.Status.ContainerStatuses {
		if !c.Ready {
			ready = corev1.ConditionFalse
		}
	}
	t := b.p.CreationTimestamp
	conds := []corev1.PodCondition{
		{Type: corev1.PodInitialized, Status: corev1.ConditionTrue, LastTransitionTime: t},
		{Type: corev1.PodReady, Status: ready, LastTransitionTime: t},
		{Type: corev1.ContainersReady, Status: ready, LastTransitionTime: t},
		{Type: corev1.PodScheduled, Status: corev1.ConditionTrue, LastTransitionTime: t},
	}
	if ready == corev1.ConditionFalse {
		var names []string
		for _, c := range b.p.Status.ContainerStatuses {
			if !c.Ready {
				names = append(names, c.Name)
			}
		}
		msg := fmt.Sprintf("containers with unready status: %v", names)
		conds[1].Reason, conds[1].Message = "ContainersNotReady", msg
		conds[2].Reason, conds[2].Message = "ContainersNotReady", msg
	}
	b.p.Status.Conditions = conds
	return b
}

// unschedulable marks the pod Pending with the scheduler's message.
func (b *podBuilder) unschedulable(msg string) *podBuilder {
	b.p.Status.Phase = corev1.PodPending
	b.p.Status.Conditions = []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable,
		Message: msg, LastTransitionTime: b.p.CreationTimestamp,
	}}
	return b
}

func (b *podBuilder) build() *corev1.Pod { return b.p }

func running(name, image string, started time.Duration, ready bool, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{
		Name: name, Image: image, ImageID: imageID(image), ContainerID: "containerd://" + name,
		Ready: ready, Started: ptr(true), RestartCount: restarts,
		State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: ago(started)}},
	}
}

func waiting(name, image, reason, msg string, restarts int32) corev1.ContainerStatus {
	return corev1.ContainerStatus{
		Name: name, Image: image, Started: ptr(false), RestartCount: restarts,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: msg}},
	}
}

func withLast(cs corev1.ContainerStatus, reason string, code int32, finished time.Duration, msg string) corev1.ContainerStatus {
	cs.LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
		Reason: reason, ExitCode: code, Message: msg,
		StartedAt: ago(finished + 20*time.Second), FinishedAt: ago(finished),
		ContainerID: "containerd://" + cs.Name + "-previous",
	}}
	cs.ImageID = imageID(cs.Image)
	return cs
}

func imageID(image string) string { return image + "@sha256:" + fmt.Sprintf("%064x", len(image)) }

func container(name, image string) corev1.Container {
	return corev1.Container{Name: name, Image: image}
}

func withResources(c corev1.Container, req, lim corev1.ResourceList) corev1.Container {
	c.Resources = corev1.ResourceRequirements{Requests: req, Limits: lim}
	return c
}

func withPort(c corev1.Container, name string, port int32) corev1.Container {
	c.Ports = append(c.Ports, corev1.ContainerPort{Name: name, ContainerPort: port, Protocol: corev1.ProtocolTCP})
	return c
}

func httpProbe(path string, port int, delay, period, timeout, failure int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstr.FromInt(port), Scheme: corev1.URISchemeHTTP}},
		InitialDelaySeconds: delay, PeriodSeconds: period, TimeoutSeconds: timeout, FailureThreshold: failure, SuccessThreshold: 1,
	}
}

// ---- workloads ----

type deployStatus struct {
	updated, ready, available int32
	replicas                  int32 // status.replicas; defaults to spec replicas
	progressing               *appsv1.DeploymentCondition
	revision                  string
}

func deployment(ns, name string, replicas int32, image string, st deployStatus) *appsv1.Deployment {
	labels := map[string]string{"app": name}
	if st.revision == "" {
		st.revision = "1"
	}
	if st.replicas == 0 {
		st.replicas = replicas
	}
	d := &appsv1.Deployment{
		TypeMeta:   typeMeta("apps/v1", "Deployment"),
		ObjectMeta: meta("Deployment", ns, name, 30*24*time.Hour),
		Spec: appsv1.DeploymentSpec{
			Replicas:                ptr(replicas),
			Selector:                &metav1.LabelSelector{MatchLabels: labels},
			ProgressDeadlineSeconds: ptr(int32(600)),
			RevisionHistoryLimit:    ptr(int32(10)),
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{
				MaxSurge: ptr(intstr.FromString("25%")), MaxUnavailable: ptr(intstr.FromString("25%")),
			}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: name, Image: image}}},
			},
		},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration:  1,
			Replicas:            st.replicas,
			UpdatedReplicas:     st.updated,
			ReadyReplicas:       st.ready,
			AvailableReplicas:   st.available,
			UnavailableReplicas: st.replicas - st.available,
		},
	}
	d.Annotations = map[string]string{"deployment.kubernetes.io/revision": st.revision}
	avail := appsv1.DeploymentCondition{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue, Reason: "MinimumReplicasAvailable",
		Message: "Deployment has minimum availability.", LastUpdateTime: ago(time.Hour), LastTransitionTime: ago(time.Hour)}
	if st.available < replicas-replicas/4 {
		avail.Status, avail.Reason, avail.Message = corev1.ConditionFalse, "MinimumReplicasUnavailable", "Deployment does not have minimum availability."
	}
	prog := appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable",
		Message: fmt.Sprintf("ReplicaSet %q has successfully progressed.", name+"-x"), LastUpdateTime: ago(time.Hour), LastTransitionTime: ago(time.Hour)}
	if st.progressing != nil {
		prog = *st.progressing
	}
	d.Status.Conditions = []appsv1.DeploymentCondition{avail, prog}
	return d
}

func progressingCond(reason, rs string, age time.Duration) *appsv1.DeploymentCondition {
	c := &appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing, Reason: reason, LastUpdateTime: ago(age), LastTransitionTime: ago(age)}
	switch reason {
	case "ProgressDeadlineExceeded":
		c.Status = corev1.ConditionFalse
		c.Message = fmt.Sprintf("ReplicaSet %q has timed out progressing.", rs)
	case "ReplicaSetUpdated":
		c.Status = corev1.ConditionTrue
		c.Message = fmt.Sprintf("ReplicaSet %q is progressing.", rs)
	default:
		c.Status = corev1.ConditionTrue
		c.Message = fmt.Sprintf("ReplicaSet %q has successfully progressed.", rs)
	}
	return c
}

func replicaSet(d *appsv1.Deployment, hash, revision string, replicas, ready int32, age time.Duration) *appsv1.ReplicaSet {
	labels := map[string]string{"app": d.Name, "pod-template-hash": hash}
	rs := &appsv1.ReplicaSet{
		TypeMeta:   typeMeta("apps/v1", "ReplicaSet"),
		ObjectMeta: meta("ReplicaSet", d.Namespace, d.Name+"-"+hash, age),
		Spec: appsv1.ReplicaSetSpec{
			Replicas: ptr(replicas),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: d.Spec.Template.Spec},
		},
		Status: appsv1.ReplicaSetStatus{Replicas: replicas, ReadyReplicas: ready, AvailableReplicas: ready},
	}
	rs.UID = types.UID("rs-" + d.Name + "-" + hash)
	rs.Labels = labels
	rs.Annotations = map[string]string{"deployment.kubernetes.io/revision": revision}
	rs.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: d.Name, UID: d.UID, Controller: ptr(true)}}
	return rs
}

// ---- events ----

func event(involved runtime.Object, fieldPath, typ, reason, msg string, count int32, first, last time.Duration) *corev1.Event {
	var ref corev1.ObjectReference
	source := corev1.EventSource{Component: "kubelet"}
	switch o := involved.(type) {
	case *corev1.Pod:
		ref = corev1.ObjectReference{Kind: "Pod", APIVersion: "v1", Namespace: o.Namespace, Name: o.Name, UID: o.UID, FieldPath: fieldPath}
		if o.Spec.NodeName != "" {
			source.Host = o.Spec.NodeName
		}
		if reason == "FailedScheduling" {
			source = corev1.EventSource{Component: "default-scheduler"}
		}
	case *corev1.PersistentVolumeClaim:
		ref = corev1.ObjectReference{Kind: "PersistentVolumeClaim", APIVersion: "v1", Namespace: o.Namespace, Name: o.Name, UID: o.UID}
		source = corev1.EventSource{Component: "persistentvolume-controller"}
	case *appsv1.ReplicaSet:
		ref = corev1.ObjectReference{Kind: "ReplicaSet", APIVersion: "apps/v1", Namespace: o.Namespace, Name: o.Name, UID: o.UID}
		source = corev1.EventSource{Component: "replicaset-controller"}
	case *appsv1.Deployment:
		ref = corev1.ObjectReference{Kind: "Deployment", APIVersion: "apps/v1", Namespace: o.Namespace, Name: o.Name, UID: o.UID}
		source = corev1.EventSource{Component: "deployment-controller"}
	}
	return &corev1.Event{
		TypeMeta:            typeMeta("v1", "Event"),
		ObjectMeta:          meta("Event", ref.Namespace, eventName(ref, reason, msg), first),
		InvolvedObject:      ref,
		Type:                typ,
		Reason:              reason,
		Message:             msg,
		Count:               count,
		FirstTimestamp:      ago(first),
		LastTimestamp:       ago(last),
		Source:              source,
		ReportingController: source.Component,
		ReportingInstance:   source.Host,
	}
}

func eventName(ref corev1.ObjectReference, reason, msg string) string {
	h := fnv.New64a()
	h.Write([]byte(ref.Name + ref.FieldPath + reason + msg))
	return fmt.Sprintf("%s.%016x", ref.Name, h.Sum64())
}

func pvc(ns, name, class, size string, phase corev1.PersistentVolumeClaimPhase) *corev1.PersistentVolumeClaim {
	c := &corev1.PersistentVolumeClaim{
		TypeMeta:   typeMeta("v1", "PersistentVolumeClaim"),
		ObjectMeta: meta("PersistentVolumeClaim", ns, name, 25*time.Minute),
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources:   corev1.VolumeResourceRequirements{Requests: rl("storage", size)},
			VolumeMode:  ptr(corev1.PersistentVolumeFilesystem),
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: phase},
	}
	if class != "" {
		c.Spec.StorageClassName = ptr(class)
	}
	return c
}

func configMap(ns, name string, data map[string]string) *corev1.ConfigMap {
	return &corev1.ConfigMap{TypeMeta: typeMeta("v1", "ConfigMap"), ObjectMeta: meta("ConfigMap", ns, name, 30*24*time.Hour), Data: data}
}

func secret(ns, name string, keys ...string) *corev1.Secret {
	s := &corev1.Secret{TypeMeta: typeMeta("v1", "Secret"), ObjectMeta: meta("Secret", ns, name, 30*24*time.Hour), Type: corev1.SecretTypeOpaque, Data: map[string][]byte{}}
	for _, k := range keys {
		s.Data[k] = []byte("redacted")
	}
	return s
}
