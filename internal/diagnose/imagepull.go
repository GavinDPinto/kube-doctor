package diagnose

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

type imageRef struct {
	Registry string
	Repo     string
	Tag      string
	Digest   string
}

func parseImage(image string) imageRef {
	var r imageRef
	rest := image
	if i := strings.Index(rest, "@"); i >= 0 {
		r.Digest = rest[i+1:]
		rest = rest[:i]
	}
	if i := strings.LastIndex(rest, ":"); i > strings.LastIndex(rest, "/") {
		r.Tag = rest[i+1:]
		rest = rest[:i]
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 2 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		r.Registry, r.Repo = parts[0], parts[1]
	} else {
		r.Registry, r.Repo = "docker.io", rest
		if !strings.Contains(rest, "/") {
			r.Repo = "library/" + rest
		}
	}
	return r
}

func (r imageRef) display() string {
	s := r.Registry + "/" + r.Repo
	if r.Tag != "" {
		s += ":" + r.Tag
	}
	if r.Digest != "" {
		s += "@" + r.Digest
	}
	return s
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

func (e *engine) imagePull(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	w := e.workloadOf(p)
	c := findContainer(p, cs.Name)
	image := cs.Image
	if c != nil {
		image = c.Image
	}
	ref := parseImage(image)
	wait := cs.State.Waiting

	evs := e.containerEvents(p, cs.Name, false)
	// "Failed to pull image ..." carries the registry's error; the plain
	// "Error: ErrImagePull" events do not.
	failed := matchEvents(evs, "Failed", "to pull image")
	podEvs := e.snap.EventsFor("Pod", p.Namespace, p.Name)
	secretEvs := matchEvents(podEvs, "", "unable to retrieve some image pull secrets")

	f := &Finding{
		Severity: SeverityCritical,
		Evidence: []string{waitingLine(wait), "Image: " + image},
	}
	f.Evidence = append(f.Evidence, eventLines(lastN(failed, 1))...)
	f.Evidence = append(f.Evidence, eventLines(lastN(secretEvs, 1))...)

	// Gather all error text the kubelet gave us.
	text := strings.ToLower(wait.Message)
	for _, ev := range failed {
		text += "\n" + strings.ToLower(ev.Message)
	}

	var pullSecrets []string
	for _, s := range p.Spec.ImagePullSecrets {
		pullSecrets = append(pullSecrets, s.Name)
	}
	var missing []string
	if e.snap.HasConfigData {
		for _, s := range pullSecrets {
			if e.snap.Secret(p.Namespace, s) == nil {
				missing = append(missing, s)
			}
		}
	}
	if len(missing) == 0 && len(secretEvs) > 0 {
		missing = pullSecrets
	}

	setImageCmd := fmt.Sprintf("kubectl -n %s set image %s %s=%s:<existing-tag>", p.Namespace, w.ref(), cs.Name, strings.TrimPrefix(ref.Registry+"/"+ref.Repo, "docker.io/library/"))
	createSecret := fmt.Sprintf("kubectl -n %s create secret docker-registry regcred --docker-server=%s --docker-username=<user> --docker-password=<token>", p.Namespace, ref.Registry)

	authFailed := containsAny(text, "unauthorized", "authentication required", "no basic auth credentials", "403 forbidden", "401", "denied: ", "authorization failed", "insufficient_scope")
	ambiguousDenied := strings.Contains(text, "pull access denied") || strings.Contains(text, "repository does not exist or may require authorization")

	switch {
	case wait.Reason == "InvalidImageName" || containsAny(text, "invalid reference format", "couldn't parse image reference"):
		f.ID = IDImagePullInvalidName
		f.Title = fmt.Sprintf("Image name %q is not valid", image)
		f.RootCause = "The image reference cannot be parsed, so the kubelet never tries to pull it. Image names must be lowercase and tags may only contain letters, digits, '_', '.' and '-'."
		f.Fix.Summary = "Correct the image reference in the pod template."
		f.Fix.YAML = podSpecYAML(w, fmt.Sprintf("containers:\n  - name: %s\n    image: %s:<tag>", cs.Name, strings.ToLower(ref.Registry+"/"+ref.Repo)))

	case wait.Reason == "ErrImageNeverPull":
		f.ID = IDImagePull
		f.Title = fmt.Sprintf("Image %q is not on the node and imagePullPolicy is Never", image)
		f.RootCause = "imagePullPolicy: Never tells the kubelet to only use images already present on the node, and this node does not have it."
		f.Fix.Summary = "Load the image onto the node (kind load docker-image / minikube image load) or change imagePullPolicy to IfNotPresent."
		f.Fix.YAML = podSpecYAML(w, fmt.Sprintf("containers:\n  - name: %s\n    imagePullPolicy: IfNotPresent", cs.Name))

	case len(missing) > 0:
		f.ID = IDImagePullMissingSecret
		f.Title = fmt.Sprintf("imagePullSecret %q does not exist", strings.Join(missing, ", "))
		f.RootCause = fmt.Sprintf("The pod references the imagePullSecret %q, but no such Secret exists in namespace %s, so the kubelet pulls %s without credentials and the private registry rejects it.", strings.Join(missing, ", "), p.Namespace, ref.Registry)
		f.Fix.Summary = fmt.Sprintf("Create the Secret in namespace %s with credentials for %s (Secrets are namespaced, so a copy in another namespace does not count).", p.Namespace, ref.Registry)
		f.Fix.Commands = []string{strings.Replace(createSecret, "regcred", missing[0], 1)}

	case authFailed || (ambiguousDenied && len(pullSecrets) == 0 && ref.Registry != "docker.io"):
		f.ID = IDImagePullAuth
		f.Title = fmt.Sprintf("Registry %s refused to serve %s without valid credentials", ref.Registry, ref.Repo)
		if len(pullSecrets) == 0 {
			f.RootCause = fmt.Sprintf("%s is a private image and the pod has no imagePullSecrets (and its ServiceAccount %q provides none that work), so the pull is anonymous and gets rejected.", ref.display(), serviceAccount(p))
			f.Fix.Summary = "Create a docker-registry Secret with credentials for the registry and reference it from the pod template (or attach it to the ServiceAccount)."
			f.Fix.Commands = []string{
				createSecret,
				fmt.Sprintf("kubectl -n %s patch serviceaccount %s -p '{\"imagePullSecrets\":[{\"name\":\"regcred\"}]}'   # alternative to editing the pod template", p.Namespace, serviceAccount(p)),
			}
			f.Fix.YAML = podSpecYAML(w, "imagePullSecrets:\n  - name: regcred")
		} else {
			f.RootCause = fmt.Sprintf("The pod uses imagePullSecrets %q, but the registry still rejects the credentials. The token may be expired or lack pull rights, or the Secret's server entry does not match %q exactly.", strings.Join(pullSecrets, ", "), ref.Registry)
			f.Fix.Summary = "Recreate the Secret with a valid token for this exact registry hostname."
			f.Fix.Commands = []string{
				fmt.Sprintf("kubectl -n %s get secret %s -o jsonpath='{.data.\\.dockerconfigjson}' | base64 -d   # check the server name", p.Namespace, pullSecrets[0]),
				fmt.Sprintf("kubectl -n %s delete secret %s && %s", p.Namespace, pullSecrets[0], strings.Replace(createSecret, "regcred", pullSecrets[0], 1)),
			}
		}

	case containsAny(text, "not found", "manifest unknown", "manifest for", "unknown tag", "name unknown") || (ambiguousDenied && ref.Registry == "docker.io" && len(pullSecrets) == 0):
		f.ID = IDImagePullBadTag
		tag := ref.Tag
		if tag == "" {
			tag = "latest"
		}
		if ambiguousDenied && !containsAny(text, "not found", "manifest unknown") {
			f.Title = fmt.Sprintf("Image %s does not exist (or is private)", image)
			f.RootCause = fmt.Sprintf("Docker Hub answers \"pull access denied\" both for repositories that do not exist and for private ones. Check the spelling of %q first; if it is private, add an imagePullSecret.", ref.Repo)
		} else {
			f.Title = fmt.Sprintf("Image tag %q does not exist in %s", tag, ref.Registry+"/"+ref.Repo)
			f.RootCause = fmt.Sprintf("The registry has the repository %s but no image with tag %q. The tag is mistyped, was never pushed, or was deleted.", ref.Registry+"/"+ref.Repo, tag)
		}
		f.Fix.Summary = "Point the container at a tag that exists. List the available tags, then update the image."
		f.Fix.Commands = []string{
			fmt.Sprintf("crane ls %s   # or: skopeo list-tags docker://%s", ref.Registry+"/"+ref.Repo, ref.Registry+"/"+ref.Repo),
			setImageCmd,
		}
		f.Fix.YAML = podSpecYAML(w, fmt.Sprintf("containers:\n  - name: %s\n    image: %s:<existing-tag>", cs.Name, strings.TrimPrefix(ref.Registry+"/"+ref.Repo, "docker.io/library/")))

	case containsAny(text, "no such host", "i/o timeout", "connection refused", "dial tcp", "x509", "tls:", "context deadline exceeded", "network is unreachable"):
		f.ID = IDImagePullRegistry
		f.Title = fmt.Sprintf("Node cannot reach registry %s", ref.Registry)
		f.RootCause = "The node could not connect to the registry: the hostname does not resolve, a firewall/proxy blocks it, or its TLS certificate is not trusted by the node."
		if containsAny(text, "x509", "tls:") {
			f.RootCause = "The registry's TLS certificate is not trusted by the node's container runtime."
			f.Fix.Summary = "Install the registry's CA certificate on the nodes (for containerd: /etc/containerd/certs.d/<registry>/ca.crt), or use a registry with a public certificate."
		} else {
			f.Fix.Summary = "Check the registry hostname for typos and that nodes can reach it (DNS, egress firewall, HTTP proxy settings of the container runtime)."
		}

	default:
		f.ID = IDImagePull
		f.Title = fmt.Sprintf("Kubelet cannot pull image %s", image)
		f.RootCause = "The image pull keeps failing. The event message above has the registry's exact error."
		f.Fix.Summary = "Check the image name, tag and registry credentials; try pulling it yourself with the same credentials."
		f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s describe pod %s", p.Namespace, p.Name)}
	}

	if (ref.Tag == "" || ref.Tag == "latest") && ref.Digest == "" && f.ID != IDImagePullInvalidName {
		f.Fix.Summary += " Also pin a specific version instead of \"latest\" so rollouts are reproducible."
	}
	return f
}

func serviceAccount(p *corev1.Pod) string {
	if p.Spec.ServiceAccountName != "" {
		return p.Spec.ServiceAccountName
	}
	return "default"
}
