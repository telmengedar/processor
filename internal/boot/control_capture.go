package boot

import "os"

func LoadControlCaptureManifest() string { return os.Getenv("PROCESSOR_CONTROL_CAPTURE_MANIFEST") }
