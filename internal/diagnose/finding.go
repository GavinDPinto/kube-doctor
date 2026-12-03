// Package diagnose turns a cluster Snapshot into plain-English findings.
package diagnose

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Severity ranks how urgent a finding is.
type Severity int

// Severities, from least to most urgent.
const (
	SeverityInfo Severity = iota
	SeverityWarning
	SeverityCritical
)

func (s Severity) String() string {
	switch s {
	case SeverityCritical:
		return "critical"
	case SeverityWarning:
		return "warning"
	default:
		return "info"
	}
}

// MarshalJSON writes the severity as its name.
func (s Severity) MarshalJSON() ([]byte, error) { return json.Marshal(s.String()) }

// UnmarshalJSON reads a severity name.
func (s *Severity) UnmarshalJSON(b []byte) error {
	var name string
	if err := json.Unmarshal(b, &name); err != nil {
		return err
	}
	v, err := ParseSeverity(name)
	if err != nil {
		return err
	}
	*s = v
	return nil
}

// ParseSeverity converts a name such as "warning" into a Severity.
func ParseSeverity(name string) (Severity, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "critical", "crit", "error":
		return SeverityCritical, nil
	case "warning", "warn":
		return SeverityWarning, nil
	case "info", "", "all":
		return SeverityInfo, nil
	}
	return SeverityInfo, fmt.Errorf("unknown severity %q (want info, warning or critical)", name)
}

// Finding IDs. They are stable and safe to match on in scripts.
const (
	IDCrashLoopBackOff          = "CrashLoopBackOff"
	IDImagePullBadTag           = "ImagePull/ImageNotFound"
	IDImagePullAuth             = "ImagePull/Unauthorized"
	IDImagePullMissingSecret    = "ImagePull/MissingPullSecret"
	IDImagePullInvalidName      = "ImagePull/InvalidImageName"
	IDImagePullRegistry         = "ImagePull/RegistryUnreachable"
	IDImagePull                 = "ImagePull/Failed"
	IDOOMKilled                 = "OOMKilled"
	IDPendingResources          = "Pending/InsufficientResources"
	IDPendingTaints             = "Pending/UntoleratedTaints"
	IDPendingNodeSelector       = "Pending/NodeSelectorMismatch"
	IDPendingAffinity           = "Pending/NodeAffinityMismatch"
	IDPendingUnboundPVC         = "Pending/UnboundPVC"
	IDPendingMissingPVC         = "Pending/MissingPVC"
	IDPendingUnschedulable      = "Pending/Unschedulable"
	IDPendingCordoned           = "Pending/NodesCordoned"
	IDReadinessProbe            = "Probe/ReadinessFailing"
	IDLivenessProbe             = "Probe/LivenessFailing"
	IDStartupProbe              = "Probe/StartupFailing"
	IDConfigMissingConfigMap    = "CreateContainerConfigError/MissingConfigMap"
	IDConfigMissingConfigMapKey = "CreateContainerConfigError/MissingConfigMapKey"
	IDConfigMissingSecret       = "CreateContainerConfigError/MissingSecret"
	IDConfigMissingSecretKey    = "CreateContainerConfigError/MissingSecretKey"
	IDConfigError               = "CreateContainerConfigError"
	IDRolloutStuck              = "Deployment/RolloutStuck"
	IDDeploymentReplicaFailure  = "Deployment/ReplicaFailure"
	IDDeploymentUnavailable     = "Deployment/Unavailable"
	IDContainerWaiting          = "Container/Waiting"
	IDPodNotReady               = "Pod/NotReady"
	IDPodFailed                 = "Pod/Failed"
)

// Resource identifies the object a finding is about.
type Resource struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Container string `json:"container,omitempty"`
}

func (r Resource) String() string {
	s := strings.ToLower(r.Kind) + "/" + r.Name
	if r.Namespace != "" {
		s = r.Namespace + "/" + s
	}
	if r.Container != "" {
		s += " (container " + r.Container + ")"
	}
	return s
}

// Fix is a concrete remedy.
type Fix struct {
	// Summary explains what to change, in plain English.
	Summary string `json:"summary"`
	// Commands are shell commands that apply or verify the fix.
	Commands []string `json:"commands,omitempty"`
	// YAML is a manifest snippet showing the change.
	YAML string `json:"yaml,omitempty"`
}

// Finding is one diagnosed problem.
type Finding struct {
	ID       string   `json:"id"`
	Severity Severity `json:"severity"`
	Resource Resource `json:"resource"`
	// Title is a one-line summary.
	Title string `json:"title"`
	// RootCause explains why it is happening.
	RootCause string `json:"rootCause"`
	// Evidence lists status lines, events and log lines backing the diagnosis.
	Evidence []string `json:"evidence,omitempty"`
	// Logs holds the last lines of the relevant container log, when fetched.
	Logs string `json:"logs,omitempty"`
	Fix  Fix    `json:"fix"`
	// AlsoAffects lists other pods with the same problem (same owner).
	AlsoAffects []string `json:"alsoAffects,omitempty"`
	// Owner is "Kind/name" of the controller owning the resource, if any.
	Owner string `json:"owner,omitempty"`
}
