//go:build !linux

package process

import (
	"fmt"
	"os"
)

const controlStateDirectory = "/var/lib/processor/control-capture"

func readControlManifest(string) ([]byte, error) { return nil, fmt.Errorf("unsupported_platform") }
func openControlSink(controlManifest) (*os.File, *os.File, *os.File, error) {
	return nil, nil, nil, fmt.Errorf("unsupported_platform")
}
