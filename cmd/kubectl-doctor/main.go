// Command kubectl-doctor is kube-doctor packaged as a kubectl plugin, so it
// runs as `kubectl doctor`.
package main

import (
	"os"

	"github.com/GavinDPinto/kube-doctor/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
