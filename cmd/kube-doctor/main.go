// Command kube-doctor diagnoses unhealthy Kubernetes workloads.
package main

import (
	"os"

	"github.com/GavinDPinto/kube-doctor/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
