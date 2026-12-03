package diagnose

import (
	"fmt"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

var (
	missingKeyRe    = regexp.MustCompile(`couldn't find key (\S+) in (ConfigMap|Secret) (\S+)/(\S+)`)
	missingObjectRe = regexp.MustCompile(`(configmap|secret) "([^"]+)" not found`)
)

// envRef describes where a container references a ConfigMap/Secret.
type envRef struct {
	envVar string // empty for envFrom
}

func findEnvRefs(c *corev1.Container, kind, name, key string) []envRef {
	var out []envRef
	for _, ev := range c.Env {
		if ev.ValueFrom == nil {
			continue
		}
		if kind == "ConfigMap" && ev.ValueFrom.ConfigMapKeyRef != nil {
			r := ev.ValueFrom.ConfigMapKeyRef
			if r.Name == name && (key == "" || r.Key == key) {
				out = append(out, envRef{envVar: ev.Name})
			}
		}
		if kind == "Secret" && ev.ValueFrom.SecretKeyRef != nil {
			r := ev.ValueFrom.SecretKeyRef
			if r.Name == name && (key == "" || r.Key == key) {
				out = append(out, envRef{envVar: ev.Name})
			}
		}
	}
	if key == "" {
		for _, ef := range c.EnvFrom {
			if kind == "ConfigMap" && ef.ConfigMapRef != nil && ef.ConfigMapRef.Name == name {
				out = append(out, envRef{})
			}
			if kind == "Secret" && ef.SecretRef != nil && ef.SecretRef.Name == name {
				out = append(out, envRef{})
			}
		}
	}
	return out
}

func (e *engine) configError(p *corev1.Pod, cs *corev1.ContainerStatus) *Finding {
	w := e.workloadOf(p)
	c := findContainer(p, cs.Name)
	wait := cs.State.Waiting
	msg := wait.Message
	evs := matchEvents(e.containerEvents(p, cs.Name, false), "Failed")
	if msg == "" && len(evs) > 0 {
		msg = evs[len(evs)-1].Message
	}

	f := &Finding{
		ID:       IDConfigError,
		Severity: SeverityCritical,
		Evidence: []string{waitingLine(wait)},
	}
	f.Evidence = append(f.Evidence, eventLines(lastN(evs, 1))...)
	retry := " The kubelet keeps retrying, so the container starts on its own once this is fixed; no restart is needed."

	if m := missingKeyRe.FindStringSubmatch(msg); m != nil {
		key, kind, ns, name := m[1], m[2], m[3], m[4]
		refs := []envRef{}
		if c != nil {
			refs = findEnvRefs(c, kind, name, key)
		}
		envVar := ""
		if len(refs) > 0 && refs[0].envVar != "" {
			envVar = refs[0].envVar
			f.Evidence = append(f.Evidence, fmt.Sprintf("Env var %s reads key %q from %s %s", envVar, key, kind, name))
		}
		existing := e.existingKeys(kind, ns, name)
		suggestion := ""
		if existing != nil {
			f.Evidence = append(f.Evidence, fmt.Sprintf("%s %s has keys: %s", kind, name, strings.Join(existing, ", ")))
			suggestion = closest(key, existing)
		}
		lower := strings.ToLower(kind)
		if kind == "ConfigMap" {
			f.ID = IDConfigMissingConfigMapKey
		} else {
			f.ID = IDConfigMissingSecretKey
		}
		f.Title = fmt.Sprintf("%s %q has no key %q", kind, name, key)
		f.RootCause = fmt.Sprintf("The container reads key %q from %s %s/%s", key, kind, ns, name)
		if envVar != "" {
			f.RootCause += fmt.Sprintf(" (for env var %s)", envVar)
		}
		f.RootCause += ", but that key does not exist, so the kubelet refuses to create the container."
		if suggestion != "" {
			f.RootCause += fmt.Sprintf(" The %s has a key %q, which looks like what was meant.", lower, suggestion)
			f.Fix.Summary = fmt.Sprintf("Either fix the reference to use key %q, or add key %q to the %s.", suggestion, key, lower)
		} else {
			f.Fix.Summary = fmt.Sprintf("Add key %q to the %s, or mark the reference optional: true if the app can run without it.", key, lower)
		}
		f.Fix.Summary += retry
		if kind == "ConfigMap" {
			f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s patch configmap %s --type merge -p '{\"data\":{\"%s\":\"<value>\"}}'", ns, name, key)}
		} else {
			f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s patch secret %s --type merge -p '{\"stringData\":{\"%s\":\"<value>\"}}'", ns, name, key)}
		}
		if envVar != "" {
			refKey := "configMapKeyRef"
			if kind == "Secret" {
				refKey = "secretKeyRef"
			}
			fixedKey := key
			comment := "   # must exist in the " + lower
			if suggestion != "" {
				fixedKey = suggestion
				comment = fmt.Sprintf("   # was %q", key)
			}
			f.Fix.YAML = podSpecYAML(w, fmt.Sprintf("%s:\n  - name: %s\n    env:\n      - name: %s\n        valueFrom:\n          %s:\n            name: %s\n            key: %s%s",
				containerKey(p, cs.Name), cs.Name, envVar, refKey, name, fixedKey, comment))
		}
		return f
	}

	if m := missingObjectRe.FindStringSubmatch(msg); m != nil {
		kind, name := "ConfigMap", m[2]
		if m[1] == "secret" {
			kind = "Secret"
		}
		var refs []envRef
		if c != nil {
			refs = findEnvRefs(c, kind, name, "")
		}
		var vars []string
		for _, r := range refs {
			if r.envVar != "" {
				vars = append(vars, r.envVar)
			} else {
				vars = append(vars, "envFrom")
			}
		}
		if len(vars) > 0 {
			f.Evidence = append(f.Evidence, fmt.Sprintf("Referenced by: %s", strings.Join(vars, ", ")))
		}
		if kind == "ConfigMap" {
			f.ID = IDConfigMissingConfigMap
		} else {
			f.ID = IDConfigMissingSecret
		}
		f.Title = fmt.Sprintf("%s %q does not exist", kind, name)
		f.RootCause = fmt.Sprintf("The container's environment comes from %s %q, which does not exist in namespace %s, so the kubelet refuses to create the container.", kind, name, p.Namespace)
		if similar := e.similarObject(kind, p.Namespace, name); similar != "" {
			f.RootCause += fmt.Sprintf(" There is a %s named %q; the reference may be a typo.", kind, similar)
		}
		f.Fix.Summary = fmt.Sprintf("Create the %s in namespace %s (they are namespaced, so a copy elsewhere does not count), fix the name in the pod template, or mark the reference optional: true.%s", kind, p.Namespace, retry)
		if kind == "ConfigMap" {
			f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s create configmap %s --from-literal=KEY=value   # or --from-env-file=app.env", p.Namespace, name)}
			f.Fix.YAML = fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s\n  namespace: %s\ndata:\n%s", name, p.Namespace, e.dataKeysYAML(c, kind, name))
		} else {
			f.Fix.Commands = []string{fmt.Sprintf("kubectl -n %s create secret generic %s --from-literal=KEY=<value>", p.Namespace, name)}
			f.Fix.YAML = fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\n  namespace: %s\ntype: Opaque\nstringData:\n%s", name, p.Namespace, e.dataKeysYAML(c, kind, name))
		}
		return f
	}

	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "runasnonroot") && strings.Contains(low, "root"):
		f.Title = "runAsNonRoot is set, but the image runs as root"
		f.RootCause = "The pod's securityContext requires a non-root user, but the image's default user is root (UID 0), so the kubelet refuses to start it."
		f.Fix.Summary = "Set runAsUser to a non-zero UID the image supports, or build the image with a non-root USER."
		f.Fix.YAML = podSpecYAML(w, "securityContext:\n  runAsNonRoot: true\n  runAsUser: 10001")
	default:
		f.Title = fmt.Sprintf("Container %q cannot be configured", cs.Name)
		f.RootCause = "The kubelet cannot assemble the container's configuration: " + oneLine(msg)
		f.Fix.Summary = "Fix the reference named in the message." + retry
	}
	return f
}

// existingKeys lists the keys of a ConfigMap/Secret, or nil when unknown.
func (e *engine) existingKeys(kind, ns, name string) []string {
	if !e.snap.HasConfigData {
		return nil
	}
	switch kind {
	case "ConfigMap":
		if cm := e.snap.ConfigMap(ns, name); cm != nil {
			keys := sortedKeys(cm.Data)
			keys = append(keys, sortedKeys(cm.BinaryData)...)
			return keys
		}
	case "Secret":
		if s := e.snap.Secret(ns, name); s != nil {
			return sortedKeys(s.Data)
		}
	}
	return nil
}

func (e *engine) similarObject(kind, ns, name string) string {
	var names []string
	if kind == "ConfigMap" {
		for _, c := range e.snap.ConfigMaps {
			if c.Namespace == ns {
				names = append(names, c.Name)
			}
		}
	} else {
		for _, s := range e.snap.Secrets {
			if s.Namespace == ns {
				names = append(names, s.Name)
			}
		}
	}
	if c := closest(name, names); c != name {
		return c
	}
	return ""
}

// dataKeysYAML lists the keys the container expects, as a starting point
// for the missing object.
func (e *engine) dataKeysYAML(c *corev1.Container, kind, name string) string {
	var keys []string
	if c != nil {
		for _, ev := range c.Env {
			if ev.ValueFrom == nil {
				continue
			}
			if r := ev.ValueFrom.ConfigMapKeyRef; kind == "ConfigMap" && r != nil && r.Name == name {
				keys = append(keys, r.Key)
			}
			if r := ev.ValueFrom.SecretKeyRef; kind == "Secret" && r != nil && r.Name == name {
				keys = append(keys, r.Key)
			}
		}
	}
	if len(keys) == 0 {
		return "  KEY: value"
	}
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "  %s: \"<value>\"", k)
	}
	return b.String()
}
