package setup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestGeneratedDiVoidKeyMatchesOwnerFormat(t *testing.T) {
	s := prepared(t)
	key, e := s.secret("divoid-key")
	if e != nil || !regexp.MustCompile(`^[A-Z0-9]{12}\.[A-Z0-9]{24}$`).MatchString(key) {
		t.Fatal("generated key violates owner format")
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
			script := fmt.Sprintf("#!/bin/sh\n[ \"$1\" = Backend.dll ] && [ \"$2\" = ensure-key ] && [ \"$3\" = --name ] && [ \"$4\" = processor-instance ] && [ \"$5\" = --permissions ] && [ \"$6\" = read,write ] && [ \"$7\" = --key-file ] && [ \"$8\" = '%s' ] && [ \"$#\" = 8 ] || exit 9\nprintf '%%s\\n' '%s'\nprintf 'private-error' >&2\nexit %d\n", filepath.Join(dir, "divoid-key"), tc.receipt, tc.exit)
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

func TestProjectedStateRejectsEscapingSymlink(t *testing.T) {
	source := prepared(t)
	target := t.TempDir()
	if os.Symlink(filepath.Join(source.Dir, "manifest.json"), filepath.Join(target, "manifest.json")) != nil {
		t.Fatal("escaping fixture")
	}
	t.Setenv("PROCESSOR_SETUP_STATE_MODE", "projected")
	if _, e := (Store{Dir: target}).read("manifest.json"); e == nil {
		t.Fatal("escaped projection root")
	}
}
