//go:build integration

package setup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupDiVoidBootstrapsThenExecsTheHostAssembly(t *testing.T) {
	if os.Getenv("SETUP_DIVOID_CHILD") == "1" {
		os.Exit(Run(context.Background(), []string{"divoid"}, "test", nil, os.Stdout, nil))
	}
	v := preparedStores(t)
	storeEnv(t, v)
	key, e := v.DiVoid.secret("divoid-key")
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$2\" = ensure-key ]; then\nprintf '%%s\\n' '{\"outcome\":\"created\",\"userId\":7,\"apiKeyId\":8,\"keyId\":\"%s\",\"permissions\":[\"read\",\"write\"]}'\nelse\nprintf 'served:%%s\\n' \"$*\"\nfi\n", key[:12])
	if os.WriteFile(filepath.Join(dir, "dotnet"), []byte(script), 0700) != nil {
		t.Fatal("dotnet fixture")
	}
	t.Setenv("PATH", dir)
	t.Setenv("SETUP_DIVOID_CHILD", "1")
	var output bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^TestSetupDiVoidBootstrapsThenExecsTheHostAssembly$")
	cmd.Stdout, cmd.Stderr = &output, &output
	if e := cmd.Run(); e != nil {
		t.Fatalf("setup divoid: %v: %s", e, output.String())
	}
	if got := strings.TrimSpace(output.String()); got != "served:Backend.Host.dll" {
		t.Fatalf("server command = %q", got)
	}
}

func TestOwnerCLIReceiptsAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, receipt string
		exit          int
		ok            bool
	}{
		{"created", `{"outcome":"created","userId":7,"apiKeyId":8,"keyId":"ABCDEFGHIJKL","permissions":["read","write"]}`, 0, true},
		{"verified", `{"outcome":"verified","userId":7,"apiKeyId":8,"keyId":"ABCDEFGHIJKL","permissions":["write","read"]}`, 0, true},
		{"wrong-key", `{"outcome":"created","userId":7,"apiKeyId":8,"keyId":"WRONG","permissions":["read","write"]}`, 0, false},
		{"admin", `{"outcome":"created","userId":7,"apiKeyId":8,"keyId":"ABCDEFGHIJKL","permissions":["admin","read","write"]}`, 0, false},
		{"no-identity", `{"outcome":"created","userId":0,"apiKeyId":8,"keyId":"ABCDEFGHIJKL","permissions":["read","write"]}`, 0, false},
		{"multiple", `{} {}`, 0, false},
		{"operational", `{}`, 1, false},
		{"refused", `{}`, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := Store{Dir: dir}
			if s.write("divoid-key", []byte("ABCDEFGHIJKL.ABCDEFGHIJKLMNOPQRSTUVWX")) != nil {
				t.Fatal("key fixture")
			}
			binary := filepath.Join(dir, "dotnet")
			script := fmt.Sprintf("#!/bin/sh\n[ \"$1\" = Backend.Host.dll ] && [ \"$2\" = ensure-key ] && [ \"$3\" = --name ] && [ \"$4\" = processor-instance ] && [ \"$5\" = --permissions ] && [ \"$6\" = read,write ] && [ \"$7\" = --key-file ] && [ \"$8\" = '%s' ] && [ \"$#\" = 8 ] || exit 9\nprintf '%%s\\n' '%s'\nprintf 'private-error' >&2\nexit %d\n", filepath.Join(dir, "divoid-key"), tc.receipt, tc.exit)
			if os.WriteFile(binary, []byte(script), 0700) != nil {
				t.Fatal("cli fixture")
			}
			t.Setenv("PATH", dir)
			r, e := ensureOwnerPrincipal(context.Background(), BootstrapInput{Directory: dir, Instance: "instance", Environment: os.Environ()})
			if (e == nil) != tc.ok {
				t.Fatal("receipt decision")
			}
			if tc.ok && (r.Principal != 7 || r.Instance != "instance") {
				t.Fatal("receipt identity")
			}
		})
	}
}
