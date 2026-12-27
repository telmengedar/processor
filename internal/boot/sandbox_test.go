package boot

import (
	"strings"
	"testing"
)

func TestLoadScriptSandbox_Setting_ReturnsTheModeOrRefuses(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		env   map[string]string
		mode  string
		fails bool
	}{
		{"unset", map[string]string{}, "landlock", false},
		{"landlock", map[string]string{"PROCESSOR_SCRIPT_SANDBOX": "landlock"}, "landlock", false},
		{"sealed", map[string]string{"PROCESSOR_SCRIPT_SANDBOX": "sealed"}, "sealed", false},
		{"empty", map[string]string{"PROCESSOR_SCRIPT_SANDBOX": ""}, "", true},
		{"unknown", map[string]string{"PROCESSOR_SCRIPT_SANDBOX": "trusted"}, "", true},
		{"other case", map[string]string{"PROCESSOR_SCRIPT_SANDBOX": "Sealed"}, "", true},
		{"padded", map[string]string{"PROCESSOR_SCRIPT_SANDBOX": "sealed "}, "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			mode, err := loadScriptSandbox(func(key string) (string, bool) {
				value, present := test.env[key]
				return value, present
			})
			if mode != test.mode || (err != nil) != test.fails || err != nil && !strings.Contains(err.Error(), "PROCESSOR_SCRIPT_SANDBOX") {
				t.Fatalf("%q %v", mode, err)
			}
		})
	}
}
