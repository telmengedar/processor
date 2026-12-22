//go:build integration

package workflowapi

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compileProbes(t *testing.T, probes map[string]string) string {
	t.Helper()

	overlay := map[string]map[string]string{"Replace": {}}
	for name, source := range probes {
		virtual, err := filepath.Abs(name)
		if err != nil {
			t.Fatal(err)
		}
		stored := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(stored, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		overlay["Replace"][virtual] = stored
	}
	encoded, err := json.Marshal(overlay)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(file, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("go", "build", "-gcflags=-e", "-overlay="+file, ".").CombinedOutput()
	if err == nil {
		t.Fatalf("the probes compiled:\n%s", output)
	}
	return string(output)
}

func TestTheCompilerRefusesEveryWayAroundTheWireShapes(t *testing.T) {
	t.Parallel()

	const head = "package workflowapi\n\nimport (\n\t\"github.com/telmengedar/processor/internal/process\"\n\t\"github.com/telmengedar/processor/internal/server/workflowapi/wire\"\n)\n\n"
	cases := []struct{ file, source, refusal string }{
		{"probe_body.go", head + "type loose struct{ value any }\n\nfunc looseBody() wire.Reply { return wire.OK(200, loose{}) }\n", "loose does not satisfy wire.Body"},
		{"probe_engine.go", head + "func engineBody() wire.Reply { return wire.OK(200, process.Response{}) }\n", "process.Response does not satisfy wire.Body"},
		{"probe_map.go", head + "func mapBody() wire.Reply { return wire.OK(200, map[string]any{\"error\": 1}) }\n", "does not satisfy wire.Body"},
		{"probe_field.go", head + "func rewrite(r wire.Reply) wire.Reply { r.status = 418; return r }\n", "r.status undefined"},
		{"probe_literal.go", head + "func forged() wire.Reply { return wire.Reply{418, nil} }\n", "implicit assignment to unexported field"},
		{"probe_code.go", head + "func teapot() wire.Reply { return wire.Fail(418, \"teapot\", \"\") }\n", "cannot use \"teapot\" (untyped string constant) as wire.Code"},
		{"probe_forged.go", head + "func forgedCode() wire.Reply { return wire.Fail(418, wire.Code{7}, \"\") }\n", "implicit assignment to unexported field index in struct literal of type wire.Code"},
		{"probe_shadow.go", head + "func shadow() wire.Reply { reply := struct{ code string }{\"teapot\"}; return reply }\n", "cannot use reply"},
	}
	probes := map[string]string{}
	for _, c := range cases {
		probes[c.file] = c.source
	}
	output := compileProbes(t, probes)
	for _, c := range cases {
		found := false
		for _, line := range strings.Split(output, "\n") {
			if strings.Contains(line, c.file) && strings.Contains(line, c.refusal) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: the compiler no longer refuses %q:\n%s", c.file, c.refusal, output)
		}
	}
	if _, err := os.Stat("probe_body.go"); err == nil {
		t.Fatal("a probe was written into the package")
	}
}
