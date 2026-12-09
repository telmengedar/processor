package process_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/telmengedar/processor/internal/process"
)

func TestArgumentInputsListsEveryStepFieldThatCanHoldAValue(t *testing.T) {
	t.Parallel()
	binding := func(path string) map[string]any { return map[string]any{"source": "argument", "path": path} }
	var step process.Step
	elem := reflect.ValueOf(&step).Elem()
	want := []string{"context_value"}
	for i := range elem.NumField() {
		field := elem.Type().Field(i)
		if field.IsExported() && field.Type.Kind() == reflect.Interface {
			elem.Field(i).Set(reflect.ValueOf(binding(field.Name + "_field")))
			want = append(want, field.Name+"_field")
		}
	}
	step.Context = []process.ContextItem{{Key: "c", Value: binding("context_value")}}
	if len(want) < 4 {
		t.Fatalf("scenario broken: only %v hold a value", want)
	}
	slices.Sort(want)
	if got := process.ArgumentInputs(step); !slices.Equal(got, want) {
		t.Errorf("inputs %v, want %v", got, want)
	}
}
