package server

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func blueprintFixture(t testing.TB, name string) process.Blueprint {
	t.Helper()
	raw, err := os.ReadFile("../process/testdata/blueprints/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	var b process.Blueprint
	if err := decoder.Decode(&b); err != nil {
		t.Fatal(err)
	}
	return b
}
