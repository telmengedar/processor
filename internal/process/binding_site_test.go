package process_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

type interfaceLeaf struct {
	field string
	plant func(root reflect.Value, value any)
}

func interfaceLeaves(t reflect.Type) []interfaceLeaf {
	var found []interfaceLeaf
	open := map[reflect.Type]bool{}
	var walk func(t reflect.Type, field string, reach func(reflect.Value) reflect.Value)
	walk = func(t reflect.Type, field string, reach func(reflect.Value) reflect.Value) {
		switch t.Kind() {
		case reflect.Interface:
			found = append(found, interfaceLeaf{field, func(root reflect.Value, value any) { reach(root).Set(reflect.ValueOf(&value).Elem()) }})
		case reflect.Pointer:
			walk(t.Elem(), field, func(root reflect.Value) reflect.Value {
				pointer := reach(root)
				if pointer.IsNil() {
					pointer.Set(reflect.New(t.Elem()))
				}
				return pointer.Elem()
			})
		case reflect.Slice:
			walk(t.Elem(), field, func(root reflect.Value) reflect.Value {
				list := reach(root)
				if list.Len() == 0 {
					list.Set(reflect.MakeSlice(t, 1, 1))
				}
				return list.Index(0)
			})
		case reflect.Struct:
			if open[t] {
				return
			}
			open[t] = true
			defer delete(open, t)
			for i := range t.NumField() {
				member := t.Field(i)
				if !member.IsExported() {
					continue
				}
				name := field
				if name == "" {
					name, _, _ = strings.Cut(member.Tag.Get("json"), ",")
				}
				walk(member.Type, name, func(root reflect.Value) reflect.Value { return reach(root).Field(i) })
			}
		}
	}
	walk(t, "", func(root reflect.Value) reflect.Value { return root })
	return found
}

func plantedStep(leaf interfaceLeaf, value any) process.Step {
	step := process.Step{Version: 2, Key: "s", Kind: "return"}
	leaf.plant(reflect.ValueOf(&step).Elem(), value)
	if len(step.Context) > 0 {
		step.Context[0].Key = "k"
	}
	return step
}

func TestBindingSitesYieldEveryInterfaceFieldReachableFromAStepWithItsFieldAndEntry(t *testing.T) {
	t.Parallel()
	leaves := interfaceLeaves(reflect.TypeFor[process.Step]())
	if len(leaves) == 0 {
		t.Fatal("scenario broken: the walk found no interface field in Step")
	}
	for i, leaf := range leaves {
		name := fmt.Sprintf("planted%d", i)
		planted := binding("argument", name)
		step := plantedStep(leaf, planted)
		var holding []process.BindingSite
		for _, site := range process.BindingSites(step) {
			if site.Value != nil {
				holding = append(holding, site)
			}
		}
		if len(holding) != 1 || !reflect.DeepEqual(holding[0].Value, planted) {
			t.Errorf("%s: sites holding a value %+v, want exactly the planted binding", leaf.field, holding)
			continue
		}
		wantEntry := ""
		if leaf.field == "context" {
			wantEntry = "k"
		}
		if holding[0].Field != leaf.field || holding[0].Entry != wantEntry {
			t.Errorf("%s: site is field %q entry %q, want field %q entry %q", leaf.field, holding[0].Field, holding[0].Entry, leaf.field, wantEntry)
		}
		if got := process.ArgumentInputs(step); !slices.Equal(got, []string{name}) {
			t.Errorf("%s: ArgumentInputs %v, want [%s]", leaf.field, got, name)
		}
	}
}

func TestToolHasNoInterfaceFieldReachableFromIt(t *testing.T) {
	t.Parallel()
	if found := interfaceLeaves(reflect.TypeFor[process.Tool]()); len(found) != 0 {
		t.Fatalf("Tool holds %d interface fields: decide whether they can hold a binding", len(found))
	}
}

func sitesBlueprint(t *testing.T, version int, step process.Step) process.Blueprint {
	t.Helper()
	encoded, err := json.Marshal(step)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatal(err)
	}
	return process.Blueprint{Version: version, Name: "sites", Entry: "s", Inputs: map[string]process.Declaration{"text": {Type: "string"}}, Outputs: map[string]process.Declaration{"reply": {Type: "string"}}, Nodes: []process.DraftNode{{Symbol: "s", Type: "process-step", Name: "s", Body: body}}}
}

func TestAMalformedBindingInAnyInterfaceFieldOfAStepIsRefusedAtThatField(t *testing.T) {
	t.Parallel()
	for _, leaf := range interfaceLeaves(reflect.TypeFor[process.Step]()) {
		t.Run(leaf.field, func(t *testing.T) {
			err := process.Validate(context.Background(), sitesBlueprint(t, 2, plantedStep(leaf, binding("nowhere", ""))))
			if err == nil || !strings.Contains(err.Error(), "unsupported v2 binding source") {
				t.Fatalf("scenario broken: the malformed binding is not refused as such: %v", err)
			}
			if where, ok := process.LocationOf(err); !ok || where != (process.Location{Symbol: "s", Field: leaf.field}) {
				t.Errorf("location %+v (%v), want symbol s field %s", where, ok, leaf.field)
			}
		})
	}
}

func TestAMalformedBindingInInputOutputOrContextOfAVersionOneStepIsRefused(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"input", "output", "context"} {
		t.Run(field, func(t *testing.T) {
			var leaf interfaceLeaf
			for _, candidate := range interfaceLeaves(reflect.TypeFor[process.Step]()) {
				if candidate.field == field {
					leaf = candidate
				}
			}
			step := plantedStep(leaf, binding("nowhere", ""))
			step.Version = 1
			err := process.Validate(context.Background(), sitesBlueprint(t, 1, step))
			if err == nil || !strings.Contains(err.Error(), "invalid binding source") {
				t.Fatalf("the malformed binding is not refused as such: %v", err)
			}
		})
	}
}
