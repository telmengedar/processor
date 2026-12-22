//go:build integration

package setup

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestSetupFailuresNeverPrintCredentials(t *testing.T) {
	v := preparedStores(t)
	s := v.Processor
	storeEnv(t, v)
	var output bytes.Buffer
	code := Run(context.Background(), []string{"divoid"}, "test", nil, &output, nil)
	if code != 1 || !strings.Contains(output.String(), "setup refused") {
		t.Fatal("bootstrap failure not contained")
	}
	for _, name := range secretNames {
		key, _ := s.secret(name)
		if strings.Contains(output.String(), key) {
			t.Fatal("secret printed")
		}
	}
}
