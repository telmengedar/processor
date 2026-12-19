package main

import (
	"bytes"
	"embed"
	"encoding/json"

	"github.com/telmengedar/processor/internal/process"
)

//go:embed seeds/*.json
var seeds embed.FS

func seedBlueprint(name string) (process.Blueprint, error) {
	var b process.Blueprint
	raw, err := seeds.ReadFile("seeds/" + name + ".json")
	if err != nil {
		return b, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	err = decoder.Decode(&b)
	return b, err
}
