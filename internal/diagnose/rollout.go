package diagnose

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

var rsInMessageRe = regexp.MustCompile(`ReplicaSet "([^"]+)"`)

func deploymentCondition(d *appsv1.Deployment, t appsv1.DeploymentConditionType) *appsv1.DeploymentCondition {
	for i := range d.Status.Conditions {
		if d.Status.Conditions[i].Type == t {
			return &d.Status.Conditions[i]
		}
	}
	return nil
}

// PodStatus returns a short status like kubectl's STATUS column.
func PodStatus(p *corev1.Pod) string {
	if p.DeletionTimestamp != nil {
		return "Terminating"
	}
	if p.Status.Reason != "" && p.Status.Phase == corev1.PodFailed {
		return p.Status.Reason
	}
	for _, cs := range p.Status.InitContainerStatuses {
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "PodInitializing" {
			return "Init:" + w.Reason
		}
	}
	for _, cs := range p.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil && w.Reason != "" {
			return w.Reason
		}
	}
	for _, cs := range p.Status.ContainerStatuses {
		if t := cs.State.Terminated; t != nil && t.Reason != "" {
			return t.Reason
		}
	}
	if p.Status.Phase == corev1.PodRunning {
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status != corev1.ConditionTrue {
				return "Running (not ready)"
			}
		}
	}
	return string(p.Status.Phase)
}

// newReplicaSet works out the newest ReplicaSet of a deployment.
func (e *engine) newReplicaSet(d *appsv1.Deployment) string {
	if c := deploymentCondition(d, appsv1.DeploymentProgressing); c != nil {
		if m := rsInMessageRe.FindStringSubmatch(c.Message); m != nil {
			return m[1]
		}
	}
	best, bestRev := "", -1
	for _, rs := range e.snap.ReplicaSets {
		if rs.Namespace != d.Namespace {
			continue
		}
		owned := false
		for _, o := range rs.OwnerReferences {
			if o.Kind == "Deployment" && o.Name == d.Name {
				owned = true
			}
		}
		if !owned {
			continue
		}
		rev, _ := strconv.Atoi(rs.Annotations["deployment.kubernetes.io/revision"])
		if rev > bestRev {
			best, bestRev = rs.Name, rev
		}
	}
	return best
}

func (e *engine) diagnoseDeployment(d *appsv1.Deployment) []Finding {
	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	st := d.Status
	res := Resource{Kind: "Deployment", Namespace: d.Namespace, Name: d.Name}
	var out []Finding

	progressing := deploymentCondition(d, appsv1.DeploymentProgressing)
	replicaFailure := deploymentCondition(d, appsv1.DeploymentReplicaFailure)

	counts := fmt.Sprintf("Replicas: %d desired, %d updated, %d ready, %d available, %d unavailable",
		desired, st.UpdatedReplicas, st.ReadyReplicas, st.AvailableReplicas, st.UnavailableReplicas)
	newRS := e.newReplicaSet(d)
	podSummary, failingPods := e.deploymentPods(d, newRS)
	undo := fmt.Sprintf("kubectl -n %s rollout undo deployment/%s", d.Namespace, d.Name)
	status := fmt.Sprintf("kubectl -n %s rollout status deployment/%s", d.Namespace, d.Name)

	if replicaFailure != nil && replicaFailure.Status == corev1.ConditionTrue {
		f := Finding{
			ID:       IDDeploymentReplicaFailure,
			Severity: SeverityCritical,
			Resource: res,
			Title:    "Deployment cannot create its pods",
			Evidence: []string{counts, fmt.Sprintf("Condition ReplicaFailure=True reason=%s: %s", replicaFailure.Reason, oneLine(replicaFailure.Message))},
		}
		if newRS != "" {
			f.Evidence = append(f.Evidence, eventLines(lastN(matchEvents(e.snap.EventsFor("ReplicaSet", d.Namespace, newRS), "FailedCreate"), 1))...)
		}
		low := strings.ToLower(replicaFailure.Message)
		switch {
		case strings.Contains(low, "exceeded quota"):
			f.RootCause = "The ReplicaSet controller is not allowed to create pods because the namespace's ResourceQuota is used up. Pods are rejected at admission, so they never appear."
			f.Fix.Summary = "Lower the pod requests/limits, scale down other workloads in the namespace, or raise the ResourceQuota."
			f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s describe resourcequota", d.Namespace)}
		case strings.Contains(low, "must specify") && strings.Contains(low, "limits"):
			f.RootCause = "A ResourceQuota in the namespace requires every pod to set requests/limits, and this pod template does not."
			f.Fix.Summary = "Add resources.requests and resources.limits to every container, or create a LimitRange that sets defaults."
		case strings.Contains(low, "serviceaccount") && strings.Contains(low, "not found"):
			f.RootCause = "The pod template references a ServiceAccount that does not exist, so pods are rejected."
			f.Fix.Summary = fmt.Sprintf("Create the ServiceAccount (kubectl -n %s create serviceaccount <name>) or fix serviceAccountName.", d.Namespace)
		case strings.Contains(low, "admission webhook") || strings.Contains(low, "denied the request") || strings.Contains(low, "violates podsecurity"):
			f.RootCause = "An admission controller (policy webhook or Pod Security admission) rejects the pods this Deployment tries to create."
			f.Fix.Summary = "Change the pod template to satisfy the policy named in the message (often securityContext settings), or get an exception for the workload."
		default:
			f.RootCause = "The API server rejects the pods this Deployment tries to create; the condition message says why."
			f.Fix.Summary = "Fix the cause named in the message, then the controller retries automatically."
		}
		out = append(out, f)
	}

	switch {
	case progressing != nil && progressing.Status == corev1.ConditionFalse && progressing.Reason == "ProgressDeadlineExceeded":
		deadline := int32(600)
		if d.Spec.ProgressDeadlineSeconds != nil {
			deadline = *d.Spec.ProgressDeadlineSeconds
		}
		f := Finding{
			ID:       IDRolloutStuck,
			Severity: SeverityCritical,
			Resource: res,
			Title:    fmt.Sprintf("Rollout is stuck: %d of %d replicas updated, deadline of %ds exceeded", st.UpdatedReplicas, desired, deadline),
			Evidence: []string{counts, fmt.Sprintf("Condition Progressing=False reason=ProgressDeadlineExceeded: %s", oneLine(progressing.Message))},
		}
		rev := d.Annotations["deployment.kubernetes.io/revision"]
		cause := "The rollout"
		if rev != "" {
			cause += " to revision " + rev
		}
		cause += fmt.Sprintf(" made no progress for %ds, so Kubernetes marked it as failed. It does not roll back on its own: ", deadline)
		if st.AvailableReplicas > 0 {
			cause += fmt.Sprintf("the old pods keep serving (%d available), but the new ones never become ready.", st.AvailableReplicas)
		} else {
			cause += "no pod is available, so the application is down."
		}
		if len(failingPods) > 0 {
			cause += " Status of the new pods: " + strings.Join(failingPods, ", ") + " (the pod findings below explain why)."
		}
		f.RootCause = cause
		f.Evidence = append(f.Evidence, podSummary...)
		f.Fix.Summary = "Fix the problem with the new pods and apply the corrected manifest, which starts a new rollout. To restore service right away, roll back to the previous revision."
		f.Fix.Commands = []string{undo, status, fmt.Sprintf("kubectl -n %s rollout history deployment/%s", d.Namespace, d.Name)}
		out = append(out, f)

	case d.Spec.Paused:
		if st.UpdatedReplicas < desired {
			out = append(out, Finding{
				ID:        IDRolloutStuck,
				Severity:  SeverityWarning,
				Resource:  res,
				Title:     "Rollout is paused part-way",
				RootCause: "The Deployment is paused, so changes to its pod template are not rolled out.",
				Evidence:  []string{counts, "spec.paused: true"},
				Fix: Fix{
					Summary:  "Resume the rollout when you are ready.",
					Commands: []string{fmt.Sprintf("kubectl -n %s rollout resume deployment/%s", d.Namespace, d.Name)},
				},
			})
		}

	case desired > 0 && st.AvailableReplicas < desired && (progressing == nil || progressing.Reason != "ReplicaSetUpdated") && len(out) == 0:
		sev := SeverityWarning
		title := fmt.Sprintf("Only %d of %d replicas are available", st.AvailableReplicas, desired)
		cause := "Some pods of this Deployment are not available"
		if st.AvailableReplicas == 0 {
			sev = SeverityCritical
			title = fmt.Sprintf("No replicas available (0 of %d): the application is down", desired)
			cause = "None of the pods of this Deployment are available"
		}
		if len(failingPods) > 0 {
			cause += " (status: " + strings.Join(failingPods, ", ") + "). The pod findings below explain why."
		} else {
			cause += "."
		}
		f := Finding{
			ID:        IDDeploymentUnavailable,
			Severity:  sev,
			Resource:  res,
			Title:     title,
			RootCause: cause,
			Evidence:  append([]string{counts}, podSummary...),
			Fix: Fix{
				Summary:  "Fix the pod problems reported below; the Deployment recovers by itself once the pods become ready.",
				Commands: []string{status},
			},
		}
		out = append(out, f)
	}
	return out
}

// deploymentPods summarises the deployment's pods, new ReplicaSet first,
// and returns the distinct failure states of its unready pods.
func (e *engine) deploymentPods(d *appsv1.Deployment, newRS string) ([]string, []string) {
	pods := e.snap.PodsForSelector(d.Namespace, d.Spec.Selector)
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	var lines []string
	failing := map[string]bool{}
	var failingList []string
	owners := map[string]bool{}
	for _, p := range pods {
		for _, o := range p.OwnerReferences {
			owners[o.Name] = true
		}
	}
	if len(owners) < 2 {
		newRS = "" // a single ReplicaSet: old/new tags add nothing
	}
	for _, p := range pods {
		rs := ""
		for _, o := range p.OwnerReferences {
			if o.Kind == "ReplicaSet" {
				rs = o.Name
			}
		}
		tag := ""
		if newRS != "" {
			if rs == newRS {
				tag = " [new]"
			} else {
				tag = " [old]"
			}
		}
		st := PodStatus(p)
		lines = append(lines, fmt.Sprintf("Pod %s%s: %s", p.Name, tag, st))
		if st != "Running" && st != "Succeeded" && (newRS == "" || rs == newRS) && !failing[st] {
			failing[st] = true
			failingList = append(failingList, st)
		}
	}
	if len(lines) > 6 {
		lines = append(lines[:6], fmt.Sprintf("... and %d more pods", len(lines)-6))
	}
	return lines, failingList
}
