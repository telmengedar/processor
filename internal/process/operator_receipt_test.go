package process

import (
	"strings"
	"testing"
)

func TestBindingMessageNamesEverySource(t *testing.T) {
	t.Parallel()
	runtime := &transportRuntime{}
	for _, source := range []string{"argument", "transport", "local", "exception", "result", "receipt"} {
		_, err := runtime.resolve(map[string]any{"source": source, "path": "absent"}, map[string]any{})
		if err == nil || !strings.HasSuffix(err.Error(), " from "+source+": absent") {
			t.Fatalf("%s: %v", source, err)
		}
	}
}
