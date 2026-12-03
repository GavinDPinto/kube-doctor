package cluster

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"
)

// LoadFile reads a dump produced by
//
//	kubectl get pods,events,deploy,nodes,pvc -A -o json
//
// Path "-" reads standard input. The file may hold a single List, several
// concatenated JSON documents, or YAML documents separated by "---".
// ReplicaSets, ConfigMaps and Secrets are used when present.
func LoadFile(path string) (*Snapshot, error) {
	var r io.Reader
	if path == "-" {
		r = os.Stdin
	} else {
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			// Same wording on every OS (Windows says "cannot find the path").
			return nil, fmt.Errorf("file not found: %s", path)
		}
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(bufio.NewReader(r))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	snap, err := LoadBytes(data)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return snap, nil
}

// LoadBytes parses dump contents. See LoadFile.
func LoadBytes(data []byte) (*Snapshot, error) {
	docs, err := splitDocuments(data)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{Offline: true}
	for _, doc := range docs {
		if err := snap.addDocument(doc); err != nil {
			return nil, err
		}
	}
	snap.HasNodeData = len(snap.Nodes) > 0
	// The documented dump command always includes PVCs.
	snap.HasPVCData = true
	return snap, nil
}

func splitDocuments(data []byte) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("file is empty")
	}
	var docs []json.RawMessage
	if trimmed[0] == '{' || trimmed[0] == '[' {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		for {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err == io.EOF {
				break
			} else if err != nil {
				return nil, fmt.Errorf("invalid JSON: %w", err)
			}
			docs = append(docs, raw)
		}
		return docs, nil
	}
	for _, part := range strings.Split("\n"+string(trimmed), "\n---") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		j, err := yaml.YAMLToJSON([]byte(part))
		if err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}
		docs = append(docs, j)
	}
	return docs, nil
}

type listEnvelope struct {
	Kind  string            `json:"kind"`
	Items []json.RawMessage `json:"items"`
}

func (s *Snapshot) addDocument(doc json.RawMessage) error {
	doc = bytes.TrimSpace(doc)
	if len(doc) > 0 && doc[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(doc, &items); err != nil {
			return err
		}
		for _, it := range items {
			if err := s.addDocument(it); err != nil {
				return err
			}
		}
		return nil
	}
	var env listEnvelope
	if err := json.Unmarshal(doc, &env); err != nil {
		return err
	}
	if strings.HasSuffix(env.Kind, "List") {
		for _, it := range env.Items {
			if err := s.addObject(it); err != nil {
				return err
			}
		}
		return nil
	}
	return s.addObject(doc)
}

var decoder = scheme.Codecs.UniversalDeserializer()

func (s *Snapshot) addObject(raw json.RawMessage) error {
	obj, gvk, err := decoder.Decode(raw, nil, nil)
	if err != nil {
		if runtime.IsNotRegisteredError(err) || runtime.IsMissingKind(err) {
			return nil // a kind kube-doctor does not use
		}
		return err
	}
	switch o := obj.(type) {
	case *corev1.Pod:
		s.Pods = append(s.Pods, *o)
	case *corev1.Event:
		s.Events = append(s.Events, *o)
	case *appsv1.Deployment:
		s.Deployments = append(s.Deployments, *o)
	case *appsv1.ReplicaSet:
		s.ReplicaSets = append(s.ReplicaSets, *o)
	case *corev1.Node:
		s.Nodes = append(s.Nodes, *o)
	case *corev1.PersistentVolumeClaim:
		s.PersistentVolumeClaims = append(s.PersistentVolumeClaims, *o)
	case *corev1.ConfigMap:
		s.ConfigMaps = append(s.ConfigMaps, *o)
		s.HasConfigData = true
	case *corev1.Secret:
		s.Secrets = append(s.Secrets, *o)
		s.HasConfigData = true
	default:
		_ = gvk // other kinds are ignored
	}
	return nil
}
