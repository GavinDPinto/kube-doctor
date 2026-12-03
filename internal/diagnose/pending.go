package diagnose

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// Reasons a node cannot run a pod, in the order they are reported.
const (
	reasonCordoned     = "cordoned"
	reasonNotReady     = "notready"
	reasonTaint        = "taint"
	reasonNodeSelector = "nodeselector"
	reasonAffinity     = "affinity"
	reasonResources    = "resources"
)

type nodeVerdict struct {
	node    string
	reasons map[string][]string // reason -> details
}

// podRequests returns the effective requests of a pod: the sum of its
// containers, or the largest init container if that is bigger.
func podRequests(p *corev1.Pod) corev1.ResourceList {
	total := corev1.ResourceList{}
	for _, c := range p.Spec.Containers {
		for name, q := range c.Resources.Requests {
			cur := total[name]
			cur.Add(q)
			total[name] = cur
		}
	}
	for _, c := range p.Spec.InitContainers {
		for name, q := range c.Resources.Requests {
			if cur, ok := total[name]; !ok || q.Cmp(cur) > 0 {
				total[name] = q.DeepCopy()
			}
		}
	}
	for name, q := range p.Spec.Overhead {
		cur := total[name]
		cur.Add(q)
		total[name] = cur
	}
	return total
}

// nodeFree returns allocatable minus the requests of pods bound to the node.
func (e *engine) nodeFree(n *corev1.Node) corev1.ResourceList {
	free := corev1.ResourceList{}
	for name, q := range n.Status.Allocatable {
		free[name] = q.DeepCopy()
	}
	podCount := int64(0)
	for i := range e.snap.Pods {
		p := &e.snap.Pods[i]
		if p.Spec.NodeName != n.Name || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		podCount++
		for name, q := range podRequests(p) {
			cur := free[name]
			cur.Sub(q)
			free[name] = cur
		}
	}
	if q, ok := free[corev1.ResourcePods]; ok {
		q.Sub(*resource.NewQuantity(podCount, resource.DecimalSI))
		free[corev1.ResourcePods] = q
	}
	return free
}

func tolerates(tols []corev1.Toleration, t corev1.Taint) bool {
	for i := range tols {
		if tols[i].ToleratesTaint(&t) {
			return true
		}
	}
	return false
}

func taintString(t corev1.Taint) string {
	if t.Value != "" {
		return fmt.Sprintf("%s=%s:%s", t.Key, t.Value, t.Effect)
	}
	return fmt.Sprintf("%s:%s", t.Key, t.Effect)
}

func matchExpr(labels map[string]string, req corev1.NodeSelectorRequirement) bool {
	val, has := labels[req.Key]
	switch req.Operator {
	case corev1.NodeSelectorOpIn:
		if !has {
			return false
		}
		for _, v := range req.Values {
			if v == val {
				return true
			}
		}
		return false
	case corev1.NodeSelectorOpNotIn:
		for _, v := range req.Values {
			if has && v == val {
				return false
			}
		}
		return true
	case corev1.NodeSelectorOpExists:
		return has
	case corev1.NodeSelectorOpDoesNotExist:
		return !has
	case corev1.NodeSelectorOpGt, corev1.NodeSelectorOpLt:
		if !has || len(req.Values) != 1 {
			return false
		}
		a, err1 := strconv.ParseInt(val, 10, 64)
		b, err2 := strconv.ParseInt(req.Values[0], 10, 64)
		if err1 != nil || err2 != nil {
			return false
		}
		if req.Operator == corev1.NodeSelectorOpGt {
			return a > b
		}
		return a < b
	}
	return false
}

func matchTerm(n *corev1.Node, term corev1.NodeSelectorTerm) bool {
	if len(term.MatchExpressions) == 0 && len(term.MatchFields) == 0 {
		return false
	}
	for _, r := range term.MatchExpressions {
		if !matchExpr(n.Labels, r) {
			return false
		}
	}
	for _, r := range term.MatchFields {
		if r.Key == "metadata.name" && !matchExpr(map[string]string{"metadata.name": n.Name}, r) {
			return false
		}
	}
	return true
}

func requiredAffinity(p *corev1.Pod) *corev1.NodeSelector {
	if p.Spec.Affinity == nil || p.Spec.Affinity.NodeAffinity == nil {
		return nil
	}
	return p.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
}

func exprString(r corev1.NodeSelectorRequirement) string {
	switch r.Operator {
	case corev1.NodeSelectorOpExists, corev1.NodeSelectorOpDoesNotExist:
		return fmt.Sprintf("%s %s", r.Key, r.Operator)
	}
	return fmt.Sprintf("%s %s (%s)", r.Key, r.Operator, strings.Join(r.Values, ", "))
}

func nodeReady(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return true
}

// evaluateNode lists every reason the pod cannot run on n.
func (e *engine) evaluateNode(p *corev1.Pod, n *corev1.Node, req corev1.ResourceList) nodeVerdict {
	v := nodeVerdict{node: n.Name, reasons: map[string][]string{}}
	add := func(r, detail string) { v.reasons[r] = append(v.reasons[r], detail) }

	if n.Spec.Unschedulable {
		add(reasonCordoned, "node is cordoned (unschedulable)")
	}
	if !nodeReady(n) {
		add(reasonNotReady, "node is NotReady")
	}
	for _, t := range n.Spec.Taints {
		if t.Effect == corev1.TaintEffectPreferNoSchedule {
			continue
		}
		if t.Key == corev1.TaintNodeUnschedulable && n.Spec.Unschedulable {
			continue // already reported as cordoned
		}
		if t.Key == corev1.TaintNodeNotReady || t.Key == corev1.TaintNodeUnreachable {
			if !nodeReady(n) {
				continue
			}
		}
		if !tolerates(p.Spec.Tolerations, t) {
			add(reasonTaint, taintString(t))
		}
	}
	for _, k := range sortedKeys(p.Spec.NodeSelector) {
		want := p.Spec.NodeSelector[k]
		if got, ok := n.Labels[k]; !ok {
			add(reasonNodeSelector, fmt.Sprintf("label %s missing (want %q)", k, want))
		} else if got != want {
			add(reasonNodeSelector, fmt.Sprintf("label %s=%q (want %q)", k, got, want))
		}
	}
	if sel := requiredAffinity(p); sel != nil {
		ok := false
		for _, term := range sel.NodeSelectorTerms {
			if matchTerm(n, term) {
				ok = true
				break
			}
		}
		if !ok {
			var failed []string
			for _, term := range sel.NodeSelectorTerms {
				for _, r := range term.MatchExpressions {
					if !matchExpr(n.Labels, r) {
						failed = append(failed, exprString(r))
					}
				}
			}
			add(reasonAffinity, "does not satisfy "+strings.Join(failed, " / "))
		}
	}
	free := e.nodeFree(n)
	for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory, corev1.ResourceEphemeralStorage} {
		want, ok := req[name]
		if !ok || want.IsZero() {
			continue
		}
		have, ok := free[name]
		if !ok {
			continue
		}
		if want.Cmp(have) > 0 {
			alloc := n.Status.Allocatable[name]
			add(reasonResources, fmt.Sprintf("insufficient %s: pod requests %s, node has %s free of %s allocatable",
				name, formatResource(name, want), formatResource(name, maxZero(have)), formatResource(name, alloc)))
		}
	}
	if q, ok := free[corev1.ResourcePods]; ok && q.Value() < 1 {
		add(reasonResources, "node is at its maximum pod count")
	}
	return v
}

func maxZero(q resource.Quantity) resource.Quantity {
	if q.Sign() < 0 {
		return resource.Quantity{}
	}
	return q
}

func podScheduledCondition(p *corev1.Pod) *corev1.PodCondition {
	for i := range p.Status.Conditions {
		if p.Status.Conditions[i].Type == corev1.PodScheduled {
			return &p.Status.Conditions[i]
		}
	}
	return nil
}

func (e *engine) pending(p *corev1.Pod) *Finding {
	w := e.workloadOf(p)
	evs := e.snap.EventsFor("Pod", p.Namespace, p.Name)
	schedEvs := lastN(matchEvents(evs, "FailedScheduling"), 1)
	cond := podScheduledCondition(p)
	schedMsg := ""
	if cond != nil && cond.Status == corev1.ConditionFalse {
		schedMsg = cond.Message
	}
	if schedMsg == "" && len(schedEvs) > 0 {
		schedMsg = schedEvs[0].Message
	}
	age := humanDuration(e.opts.Now.Sub(p.CreationTimestamp.Time))

	f := &Finding{Severity: SeverityCritical}
	f.Evidence = append(f.Evidence, fmt.Sprintf("Phase: Pending for %s, not scheduled to any node", age))
	if len(schedEvs) > 0 {
		f.Evidence = append(f.Evidence, eventLines(schedEvs)...)
	} else if schedMsg != "" {
		f.Evidence = append(f.Evidence, "PodScheduled=False: "+oneLine(schedMsg))
	}

	// 1. Volumes: an unbound or missing PVC blocks scheduling before nodes
	//    are even considered.
	if pf := e.pvcProblem(p, w, f); pf != nil {
		return pf
	}

	// 2. Simulate the scheduler's filters per node.
	if e.snap.HasNodeData && len(e.snap.Nodes) > 0 {
		req := podRequests(p)
		var verdicts []nodeVerdict
		fits := 0
		for i := range e.snap.Nodes {
			v := e.evaluateNode(p, &e.snap.Nodes[i], req)
			if len(v.reasons) == 0 {
				fits++
			}
			verdicts = append(verdicts, v)
		}
		if fits == 0 {
			return e.explainNodeVerdicts(p, w, f, verdicts, req)
		}
	}

	// 3. Fall back on what the scheduler said.
	return e.pendingFromMessage(p, w, f, schedMsg)
}

func (e *engine) pvcProblem(p *corev1.Pod, w workload, f *Finding) *Finding {
	for _, vol := range p.Spec.Volumes {
		if vol.PersistentVolumeClaim == nil {
			continue
		}
		claimName := vol.PersistentVolumeClaim.ClaimName
		pvc := e.snap.PVC(p.Namespace, claimName)
		if pvc == nil {
			if !e.snap.HasPVCData && !strings.Contains(e.schedMessage(p), "not found") {
				continue // PVCs could not be listed; do not guess
			}
			f.ID = IDPendingMissingPVC
			f.Title = fmt.Sprintf("Pod references PersistentVolumeClaim %q, which does not exist", claimName)
			f.RootCause = fmt.Sprintf("Volume %q uses claim %q, but there is no such PVC in namespace %s. The scheduler will not place the pod until it exists.", vol.Name, claimName, p.Namespace)
			f.Fix.Summary = "Create the PVC (or fix the claimName in the pod template)."
			f.Fix.YAML = fmt.Sprintf("apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  name: %s\n  namespace: %s\nspec:\n  accessModes: [\"ReadWriteOnce\"]\n  resources:\n    requests:\n      storage: 10Gi\n  # storageClassName: <omit to use the cluster default>", claimName, p.Namespace)
			return f
		}
		if pvc.Status.Phase == corev1.ClaimBound {
			continue
		}
		pvcEvs := e.snap.EventsFor("PersistentVolumeClaim", pvc.Namespace, pvc.Name)
		sc := "<none>"
		if pvc.Spec.StorageClassName != nil {
			sc = *pvc.Spec.StorageClassName
		}
		size := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
		pvcEvidence := append([]string{fmt.Sprintf("PVC %s: phase %s, storageClassName %s, requests %s, accessModes %v", pvc.Name, pvc.Status.Phase, sc, formatMemory(size), pvc.Spec.AccessModes)},
			eventLines(lastN(pvcEvs, 2))...)

		text := ""
		for _, ev := range pvcEvs {
			text += strings.ToLower(ev.Message) + "\n"
		}
		f.ID = IDPendingUnboundPVC
		f.Title = fmt.Sprintf("PersistentVolumeClaim %q is not bound", pvc.Name)
		f.Fix.Commands = []string{
			"kubectl get storageclass",
			fmt.Sprintf("kubectl -n %s describe pvc %s", pvc.Namespace, pvc.Name),
		}
		switch {
		case strings.Contains(text, "storageclass") && strings.Contains(text, "not found"):
			f.RootCause = fmt.Sprintf("The PVC asks for StorageClass %q, which does not exist, so no volume can be provisioned and the pod cannot be scheduled.", sc)
			f.Fix.Summary = "Use an existing StorageClass name (see kubectl get storageclass). storageClassName is immutable on a PVC, so delete and recreate the claim."
			f.Fix.YAML = fmt.Sprintf("apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata:\n  name: %s\n  namespace: %s\nspec:\n  storageClassName: <existing-class>   # was %q\n  accessModes: %s\n  resources:\n    requests:\n      storage: %s", pvc.Name, pvc.Namespace, sc, accessModes(pvc), formatMemory(size))
		case strings.Contains(text, "no persistent volumes available") || strings.Contains(text, "no storage class is set") || sc == "" || sc == "<none>":
			f.RootCause = "The PVC has no StorageClass (and the cluster has no default one), so it can only bind to a pre-created PersistentVolume, and none matches its size and access mode."
			f.Fix.Summary = "Set storageClassName to a class that can provision volumes dynamically, mark a StorageClass as default, or create a matching PersistentVolume."
			f.Fix.Commands = append(f.Fix.Commands, "kubectl patch storageclass <name> -p '{\"metadata\":{\"annotations\":{\"storageclass.kubernetes.io/is-default-class\":\"true\"}}}'")
		case strings.Contains(text, "waiting for first consumer"):
			// Binding waits for the pod to be scheduled; the real blocker is elsewhere.
			f.ID = ""
			continue
		case strings.Contains(text, "provisioningfailed") || matchEvents(pvcEvs, "ProvisioningFailed") != nil:
			f.RootCause = "The storage provisioner failed to create a volume for the claim. The event above has the provisioner's error (often quota, zone or permission problems)."
			f.Fix.Summary = "Fix the provisioner error shown in the events, or pick a StorageClass whose provisioner works in this cluster."
		default:
			f.RootCause = "The claim has not been bound to a volume, so the pod that mounts it cannot be scheduled."
			f.Fix.Summary = "Check the PVC events and that its StorageClass provisioner is running."
		}
		f.Evidence = append(f.Evidence, pvcEvidence...)
		return f
	}
	return nil
}

func accessModes(pvc *corev1.PersistentVolumeClaim) string {
	var s []string
	for _, m := range pvc.Spec.AccessModes {
		s = append(s, fmt.Sprintf("%q", string(m)))
	}
	return "[" + strings.Join(s, ", ") + "]"
}

func (e *engine) schedMessage(p *corev1.Pod) string {
	if c := podScheduledCondition(p); c != nil {
		return c.Message
	}
	return ""
}

func (e *engine) explainNodeVerdicts(p *corev1.Pod, w workload, f *Finding, verdicts []nodeVerdict, req corev1.ResourceList) *Finding {
	counts := map[string]int{}
	for _, v := range verdicts {
		for r := range v.reasons {
			counts[r]++
		}
	}
	// Per-node breakdown as evidence.
	sort.Slice(verdicts, func(i, j int) bool { return verdicts[i].node < verdicts[j].node })
	for _, v := range verdicts {
		var parts []string
		for _, r := range []string{reasonCordoned, reasonNotReady, reasonTaint, reasonNodeSelector, reasonAffinity, reasonResources} {
			if d := v.reasons[r]; len(d) > 0 {
				parts = append(parts, strings.Join(d, "; "))
			}
		}
		f.Evidence = append(f.Evidence, fmt.Sprintf("Node %s: %s", v.node, strings.Join(parts, "; ")))
	}

	// Nodes that pass the pod's nodeSelector and required affinity are the
	// ones it is meant to run on, so whatever blocks those is the root cause.
	// Only when no node matches is the selector/affinity itself the problem.
	var candidates []nodeVerdict
	for _, v := range verdicts {
		if len(v.reasons[reasonNodeSelector]) == 0 && len(v.reasons[reasonAffinity]) == 0 {
			candidates = append(candidates, v)
		}
	}
	primary := ""
	scope := verdicts
	if len(candidates) == 0 {
		primary = reasonAffinity
		if counts[reasonNodeSelector] >= counts[reasonAffinity] {
			primary = reasonNodeSelector
		}
	} else {
		scope = candidates
		cc := map[string]int{}
		for _, v := range candidates {
			for r := range v.reasons {
				cc[r]++
			}
		}
		best := -1
		for _, r := range []string{reasonResources, reasonTaint, reasonCordoned, reasonNotReady} {
			n := cc[r] * 2
			if r == reasonTaint && onlyControlPlaneTaints(candidates) {
				n-- // expected taints lose ties
			}
			if n > best {
				primary, best = r, n
			}
		}
	}
	total := len(verdicts)
	nodesWord := plural(len(scope), "node", "nodes")
	if len(candidates) > 0 && len(candidates) < total {
		nodesWord = fmt.Sprintf("%d nodes that match the pod's nodeSelector/affinity", len(scope))
		if len(scope) == 1 {
			nodesWord = fmt.Sprintf("only node that matches the pod's nodeSelector/affinity (%s)", scope[0].node)
		}
	}

	var others []string
	for r, n := range counts {
		if r != primary {
			others = append(others, fmt.Sprintf("%s (%s)", reasonLabel(r), plural(n, "node", "nodes")))
		}
	}
	sort.Strings(others)

	switch primary {
	case reasonResources:
		f.ID = IDPendingResources
		var reqParts []string
		for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
			if q, ok := req[name]; ok {
				reqParts = append(reqParts, fmt.Sprintf("%s %s", name, formatResource(name, q)))
			}
		}
		short := shortResources(scope)
		var roomy []string
		for _, v := range scope {
			if len(v.reasons[reasonResources]) == 0 {
				var why []string
				for _, d := range v.reasons {
					why = append(why, d...)
				}
				sort.Strings(why)
				roomy = append(roomy, fmt.Sprintf("%s (%s)", v.node, strings.Join(why, "; ")))
			}
		}
		f.Title = fmt.Sprintf("No node has enough free %s for this pod", short)
		if len(roomy) == 0 {
			f.RootCause = fmt.Sprintf("The pod requests %s, but none of the %s has that much unreserved %s.", strings.Join(reqParts, " and "), nodesWord, short)
		} else {
			f.Title = fmt.Sprintf("Not enough free %s on the nodes the pod is allowed to use", short)
			f.RootCause = fmt.Sprintf("The pod requests %s. %d of the %s do not have that much unreserved %s, and the ones that do are ruled out: %s.",
				strings.Join(reqParts, " and "), len(scope)-len(roomy), nodesWord, short, strings.Join(roomy, ", "))
			others = nil // already explained
		}
		f.RootCause += " Requests are reserved capacity: the scheduler adds up the requests of pods already on each node, regardless of their actual usage."
		f.Fix.Summary = "Lower the pod's requests to what it really uses, free up capacity (scale down or remove unused workloads), or add nodes / let the cluster autoscaler add them."
		var y strings.Builder
		y.WriteString("containers:\n")
		for _, c := range p.Spec.Containers {
			fmt.Fprintf(&y, "  - name: %s\n    resources:\n      requests:\n", c.Name)
			if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
				fmt.Fprintf(&y, "        cpu: %s   # was %s; size to observed usage\n", formatCPU(halve(q)), formatCPU(q))
			}
			if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
				fmt.Fprintf(&y, "        memory: %s   # was %s\n", formatMemory(halve(q)), formatMemory(q))
			}
		}
		f.Fix.YAML = podSpecYAML(w, y.String())
		f.Fix.Commands = []string{"kubectl describe nodes | grep -A8 'Allocated resources'", "kubectl top nodes"}
	case reasonTaint:
		f.ID = IDPendingTaints
		taints := uniqueDetails(scope, reasonTaint)
		f.Title = fmt.Sprintf("Pod does not tolerate the taint %s on the nodes it can use", strings.Join(taints, ", "))
		if len(scope) == total {
			f.Title = fmt.Sprintf("Every node has a taint the pod does not tolerate (%s)", strings.Join(taints, ", "))
		}
		verb := "carry"
		if len(scope) == 1 {
			verb = "carries"
		}
		f.RootCause = fmt.Sprintf("Taints repel pods that do not explicitly tolerate them. The %s %s the taint %s and the pod has no matching toleration.", nodesWord, verb, strings.Join(taints, ", "))
		if onlyControlPlaneTaints(scope) {
			f.RootCause += " The only nodes are control-plane nodes; application pods normally need worker nodes."
			f.Fix.Summary = "Add worker nodes to the cluster. Tolerating the control-plane taint is only reasonable for single-node test clusters."
		} else {
			f.Fix.Summary = "If the pod is meant to run on these dedicated nodes, add a toleration. Otherwise schedule it on nodes without the taint, or remove the taint if it was left over."
			f.Fix.Commands = []string{fmt.Sprintf("kubectl taint nodes <node> %s-   # remove the taint instead", taintKeyEffect(taints[0]))}
		}
		f.Fix.YAML = podSpecYAML(w, tolerationYAML(taints[0]))
	case reasonNodeSelector:
		f.ID = IDPendingNodeSelector
		var sel []string
		for _, k := range sortedKeys(p.Spec.NodeSelector) {
			sel = append(sel, k+"="+p.Spec.NodeSelector[k])
		}
		f.Title = fmt.Sprintf("No node matches nodeSelector %s", strings.Join(sel, ", "))
		f.RootCause = fmt.Sprintf("The pod may only run on nodes labelled %s, and none of the %s has those labels.", strings.Join(sel, ", "), nodesWord)
		if hint := e.labelHint(p.Spec.NodeSelector); hint != "" {
			f.RootCause += " " + hint
		}
		f.Fix.Summary = "Fix the nodeSelector to match labels that exist (kubectl get nodes --show-labels), or label the intended nodes."
		f.Fix.Commands = []string{"kubectl get nodes --show-labels", fmt.Sprintf("kubectl label node <node> %s", strings.Join(sel, " "))}
		var y strings.Builder
		y.WriteString("nodeSelector:\n")
		for _, k := range sortedKeys(p.Spec.NodeSelector) {
			fmt.Fprintf(&y, "  %s: <value-that-exists>   # was %s\n", k, yamlQuote(p.Spec.NodeSelector[k]))
		}
		f.Fix.YAML = podSpecYAML(w, y.String())
	case reasonAffinity:
		f.ID = IDPendingAffinity
		f.Title = "No node satisfies the pod's required node affinity"
		var exprs []string
		for _, term := range requiredAffinity(p).NodeSelectorTerms {
			for _, r := range term.MatchExpressions {
				exprs = append(exprs, exprString(r))
			}
		}
		f.RootCause = fmt.Sprintf("requiredDuringSchedulingIgnoredDuringExecution demands %s, and none of the %s matches. Unlike preferred affinity, required affinity is a hard rule.", strings.Join(exprs, " / "), nodesWord)
		f.Fix.Summary = "Correct the affinity values to labels that exist, label suitable nodes, or relax the rule to preferredDuringSchedulingIgnoredDuringExecution."
		f.Fix.Commands = []string{"kubectl get nodes -L topology.kubernetes.io/zone,node.kubernetes.io/instance-type,kubernetes.io/arch"}
		f.Fix.YAML = podSpecYAML(w, affinityYAML(requiredAffinity(p)))
	case reasonCordoned:
		f.ID = IDPendingCordoned
		f.Title = "All nodes are cordoned"
		f.RootCause = "Every node is marked unschedulable (kubectl cordon / drain), so no new pods can be placed."
		f.Fix.Summary = "Uncordon nodes once maintenance is done, or add new nodes."
		f.Fix.Commands = []string{"kubectl uncordon <node>"}
	default:
		f.ID = IDPendingUnschedulable
		f.Title = "No node is ready to run the pod"
		f.RootCause = "All nodes are NotReady, so the scheduler has nowhere to place the pod."
		f.Fix.Summary = "Investigate the nodes' kubelet and network (kubectl describe node)."
		f.Fix.Commands = []string{"kubectl get nodes", "kubectl describe node <node>"}
	}
	if len(others) > 0 {
		f.RootCause += fmt.Sprintf(" Across all %s, other blockers are: %s.", plural(total, "node", "nodes"), strings.Join(others, ", "))
	}
	return f
}

func halve(q resource.Quantity) resource.Quantity {
	switch q.Format {
	case resource.BinarySI:
		return *resource.NewQuantity(roundUpMemory(q.Value()/2), resource.BinarySI)
	default:
		return *resource.NewMilliQuantity(q.MilliValue()/2, q.Format)
	}
}

func reasonLabel(r string) string {
	switch r {
	case reasonResources:
		return "insufficient resources"
	case reasonTaint:
		return "untolerated taints"
	case reasonNodeSelector:
		return "nodeSelector mismatch"
	case reasonAffinity:
		return "node affinity mismatch"
	case reasonCordoned:
		return "cordoned"
	case reasonNotReady:
		return "NotReady"
	}
	return r
}

func shortResources(verdicts []nodeVerdict) string {
	set := map[string]bool{}
	for _, v := range verdicts {
		for _, d := range v.reasons[reasonResources] {
			switch {
			case strings.Contains(d, "insufficient cpu"):
				set["CPU"] = true
			case strings.Contains(d, "insufficient memory"):
				set["memory"] = true
			case strings.Contains(d, "ephemeral-storage"):
				set["ephemeral storage"] = true
			case strings.Contains(d, "pod count"):
				set["pod slots"] = true
			}
		}
	}
	var out []string
	for _, k := range []string{"CPU", "memory", "ephemeral storage", "pod slots"} {
		if set[k] {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return "capacity"
	}
	return strings.Join(out, " and ")
}

func uniqueDetails(verdicts []nodeVerdict, reason string) []string {
	set := map[string]bool{}
	var out []string
	for _, v := range verdicts {
		for _, d := range v.reasons[reason] {
			if !set[d] {
				set[d] = true
				out = append(out, d)
			}
		}
	}
	sort.Strings(out)
	return out
}

func onlyControlPlaneTaints(verdicts []nodeVerdict) bool {
	seen := false
	for _, v := range verdicts {
		for _, d := range v.reasons[reasonTaint] {
			seen = true
			if !strings.HasPrefix(d, "node-role.kubernetes.io/control-plane") && !strings.HasPrefix(d, "node-role.kubernetes.io/master") {
				return false
			}
		}
	}
	return seen
}

// taintKeyEffect turns "key=value:Effect" into "key:Effect" for kubectl taint.
func taintKeyEffect(t string) string {
	key, effect := t, ""
	if i := strings.LastIndex(t, ":"); i >= 0 {
		key, effect = t[:i], t[i+1:]
	}
	if i := strings.Index(key, "="); i >= 0 {
		key = key[:i]
	}
	return key + ":" + effect
}

func tolerationYAML(t string) string {
	keyVal, effect := t, ""
	if i := strings.LastIndex(t, ":"); i >= 0 {
		keyVal, effect = t[:i], t[i+1:]
	}
	if i := strings.Index(keyVal, "="); i >= 0 {
		return fmt.Sprintf("tolerations:\n  - key: %s\n    operator: Equal\n    value: %s\n    effect: %s", keyVal[:i], yamlQuote(keyVal[i+1:]), effect)
	}
	return fmt.Sprintf("tolerations:\n  - key: %s\n    operator: Exists\n    effect: %s", keyVal, effect)
}

func affinityYAML(sel *corev1.NodeSelector) string {
	var b strings.Builder
	b.WriteString("affinity:\n  nodeAffinity:\n    requiredDuringSchedulingIgnoredDuringExecution:\n      nodeSelectorTerms:\n")
	for _, term := range sel.NodeSelectorTerms {
		b.WriteString("        - matchExpressions:\n")
		for _, r := range term.MatchExpressions {
			fmt.Fprintf(&b, "            - key: %s\n              operator: %s\n", r.Key, r.Operator)
			if len(r.Values) > 0 {
				b.WriteString("              values: [<value-that-exists>]   # was ")
				b.WriteString(strings.Join(r.Values, ", "))
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// labelHint suggests a near-miss label value that exists on some node.
func (e *engine) labelHint(want map[string]string) string {
	for _, k := range sortedKeys(want) {
		values := map[string]bool{}
		keys := map[string]bool{}
		for _, n := range e.snap.Nodes {
			if v, ok := n.Labels[k]; ok {
				values[v] = true
			}
			for lk := range n.Labels {
				keys[lk] = true
			}
		}
		if len(values) > 0 {
			if c := closest(want[k], sortedKeys(values)); c != "" && c != want[k] {
				return fmt.Sprintf("Nodes do have %s=%q; %q looks like a typo.", k, c, want[k])
			}
			return fmt.Sprintf("Existing values of %s: %s.", k, strings.Join(sortedKeys(values), ", "))
		}
		if c := closest(k, sortedKeys(keys)); c != "" {
			return fmt.Sprintf("No node has the label key %q, but some have %q.", k, c)
		}
	}
	return ""
}

var schedPartRe = regexp.MustCompile(`^(\d+) (.+)$`)

// primarySchedulerReason reads a scheduler message such as
//
//	0/5 nodes are available: 1 node(s) had untolerated taint {a: b}, 4 node(s) didn't match Pod's node affinity/selector.
//
// and picks the root cause with the same rule as the node simulation: nodes
// that fail the pod's selector/affinity are not candidates, so whatever
// blocks the remaining nodes matters most. Returns "" if it cannot tell.
func primarySchedulerReason(msg string) string {
	_, rest, ok := strings.Cut(msg, "nodes are available: ")
	if !ok {
		return ""
	}
	total := 0
	fmt.Sscanf(msg, "0/%d", &total)
	if i := strings.Index(rest, ". preemption"); i >= 0 {
		rest = rest[:i]
	}
	rest = strings.TrimSuffix(rest, ".")
	counts := map[string]int{}
	controlPlaneOnly := true
	for _, part := range strings.Split(rest, ", ") {
		m := schedPartRe.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		text := strings.ToLower(m[2])
		switch {
		case strings.Contains(text, "insufficient") || strings.Contains(text, "too many pods"):
			counts[reasonResources] = max(counts[reasonResources], n)
		case strings.Contains(text, "taint"):
			counts[reasonTaint] += n
			if !strings.Contains(text, "control-plane") && !strings.Contains(text, "master") {
				controlPlaneOnly = false
			}
		case strings.Contains(text, "affinity/selector") || strings.Contains(text, "node selector"):
			counts[reasonNodeSelector] += n
		case strings.Contains(text, "unschedulable"):
			counts[reasonCordoned] += n
		}
	}
	if total == 0 || len(counts) == 0 {
		return ""
	}
	mismatch := counts[reasonNodeSelector]
	if mismatch >= total || (mismatch > 0 && counts[reasonResources] == 0 && (counts[reasonTaint] == 0 || controlPlaneOnly) && counts[reasonCordoned] == 0) {
		return reasonNodeSelector
	}
	best, bestN := "", 0
	for _, r := range []string{reasonResources, reasonTaint, reasonCordoned} {
		n := counts[r] * 2
		if r == reasonTaint && controlPlaneOnly {
			n--
		}
		if n > bestN {
			best, bestN = r, n
		}
	}
	return best
}

// pendingFromMessage interprets the scheduler's own message when node data
// is unavailable or the simulation found a node that should fit (e.g. pod
// anti-affinity or topology spread constraints, which are not simulated).
func (e *engine) pendingFromMessage(p *corev1.Pod, w workload, f *Finding, msg string) *Finding {
	low := strings.ToLower(msg)
	switch primarySchedulerReason(msg) {
	case reasonResources:
		low = "insufficient cpu"
	case reasonTaint:
		low = "untolerated taint"
	case reasonNodeSelector, reasonAffinity:
		low = "didn't match pod's node affinity/selector"
	}
	switch {
	case strings.Contains(low, "insufficient cpu") || strings.Contains(low, "insufficient memory") || strings.Contains(low, "too many pods"):
		f.ID = IDPendingResources
		f.Title = "No node has enough free CPU/memory for this pod"
		f.RootCause = "The scheduler reports that no node has enough unreserved capacity for the pod's requests."
		f.Fix.Summary = "Lower the pod's requests, free capacity, or add nodes."
		f.Fix.Commands = []string{"kubectl describe nodes | grep -A8 'Allocated resources'"}
	case strings.Contains(low, "untolerated taint") || strings.Contains(low, "had taint"):
		f.ID = IDPendingTaints
		f.Title = "Nodes have taints the pod does not tolerate"
		f.RootCause = "The scheduler skipped nodes because of taints the pod does not tolerate."
		f.Fix.Summary = "Add a matching toleration, or run the pod on nodes without that taint."
		f.Fix.YAML = podSpecYAML(w, "tolerations:\n  - key: <taint-key>\n    operator: Exists\n    effect: NoSchedule")
	case strings.Contains(low, "didn't match pod's node affinity/selector") || strings.Contains(low, "node(s) didn't match node selector"):
		if len(p.Spec.NodeSelector) > 0 {
			f.ID = IDPendingNodeSelector
			f.Title = "No node matches the pod's nodeSelector"
			f.RootCause = "No node has the labels the pod's nodeSelector requires."
		} else {
			f.ID = IDPendingAffinity
			f.Title = "No node satisfies the pod's node affinity"
			f.RootCause = "No node matches the pod's required node affinity."
		}
		f.Fix.Summary = "Compare the selector/affinity with the labels on your nodes and fix one of them."
		f.Fix.Commands = []string{"kubectl get nodes --show-labels"}
	case strings.Contains(low, "unbound immediate persistentvolumeclaims") || strings.Contains(low, "persistentvolumeclaim"):
		f.ID = IDPendingUnboundPVC
		f.Title = "A PersistentVolumeClaim used by the pod is not bound"
		f.RootCause = "The pod mounts a PVC that has no volume yet."
		f.Fix.Summary = "Check the PVC's StorageClass and events (kubectl describe pvc)."
	case strings.Contains(low, "anti-affinity") || strings.Contains(low, "affinity rules"):
		f.ID = IDPendingUnschedulable
		f.Title = "Pod (anti-)affinity rules cannot be satisfied"
		f.RootCause = "Required pod affinity or anti-affinity rules rule out every node, typically because a 'one replica per node' rule has more replicas than nodes."
		f.Fix.Summary = "Reduce replicas, add nodes, or use preferredDuringScheduling instead of requiredDuringScheduling for pod anti-affinity."
	case strings.Contains(low, "topology spread"):
		f.ID = IDPendingUnschedulable
		f.Title = "Topology spread constraints cannot be satisfied"
		f.RootCause = "A topologySpreadConstraint with whenUnsatisfiable: DoNotSchedule cannot be met with the current nodes."
		f.Fix.Summary = "Raise maxSkew, use whenUnsatisfiable: ScheduleAnyway, or add nodes in the missing zones."
	case msg == "":
		f.ID = IDPendingUnschedulable
		f.Title = "Pod has not been scheduled yet"
		f.Severity = SeverityWarning
		f.RootCause = "The pod is pending and the scheduler has not reported a reason. The scheduler may be down, or a custom schedulerName is set that no scheduler handles."
		if p.Spec.SchedulerName != "" && p.Spec.SchedulerName != corev1.DefaultSchedulerName {
			f.RootCause = fmt.Sprintf("The pod asks for schedulerName %q. If that scheduler is not running, nothing will ever schedule the pod.", p.Spec.SchedulerName)
		}
		f.Fix.Summary = "Check that kube-scheduler (or the named scheduler) is running."
		f.Fix.Commands = []string{"kubectl -n kube-system get pods -l component=kube-scheduler"}
	default:
		f.ID = IDPendingUnschedulable
		f.Title = "Pod cannot be scheduled"
		f.RootCause = "The scheduler cannot find a node for the pod: " + oneLine(msg)
		f.Fix.Summary = "Address the reasons listed in the scheduler message."
	}
	if len(e.snap.Warnings) > 0 && !e.snap.HasNodeData {
		f.Evidence = append(f.Evidence, "Node data unavailable, diagnosis is based on the scheduler message only")
	}
	return f
}
