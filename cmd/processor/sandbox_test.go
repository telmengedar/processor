package main

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestStateSandbox_StartCheckResult_LogsTheModeAndWhetherItPassed(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		failed error
		want   string
	}{
		{"passed", nil, `level=INFO msg="python steps run in the sandbox" sandbox=sealed`},
		{"failed", errors.New("no filter"), `level=ERROR msg="python steps cannot run on this host, publishing them is refused while that lasts" reason="no filter" sandbox=sealed`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var log strings.Builder
			stateSandbox(slog.New(slog.NewTextHandler(&log, nil)), "sealed", test.failed)
			if !strings.HasSuffix(strings.TrimSpace(log.String()), test.want) {
				t.Fatal(log.String())
			}
		})
	}
}
