package process

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
)

type locatedError struct {
	error
	where Location
}

func (e locatedError) Location() (Location, bool) { return e.where, true }

// LocationOf reports where in the draft an error from Validate or Import arose, and false when it concerns the draft as a whole.
func LocationOf(err error) (Location, bool) {
	var found interface{ Location() (Location, bool) }
	if errors.As(err, &found) {
		return found.Location()
	}
	return Location{}, false
}

func canonicalField[T any](key string) string {
	t := reflect.TypeFor[T]()
	for i := range t.NumField() {
		if name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ","); strings.EqualFold(name, key) {
			return name
		}
	}
	return key
}

type fieldError struct {
	error
	field string
}

func (e fieldError) Unwrap() error { return e.error }

type declaredError struct {
	error
	name string
}

func (e declaredError) Unwrap() error { return e.error }

func inField(field string, err error) error { return fieldError{err, field} }

func located(e *Error, member int64, cause error) *Error {
	var field fieldError
	var declared declaredError
	if errors.As(cause, &field) {
		e.at(member, field.field)
	} else {
		e.at(member, "")
	}
	if errors.As(cause, &declared) {
		e.declaring(declared.name)
	}
	return e
}

func failingField[T any](content string, cause error) string {
	var fields map[string]json.RawMessage
	if cause == nil || json.Unmarshal([]byte(content), &fields) != nil {
		return ""
	}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		var probe T
		name, _ := json.Marshal(key)
		if decode(`{`+string(name)+`:`+string(fields[key])+`}`, &probe) != nil {
			return canonicalField[T](key)
		}
	}
	return ""
}

func inMemberOrder[V any](d Definition, m map[int64]V) []int64 {
	ids := make([]int64, 0, len(m))
	for _, member := range d.Members {
		if _, ok := m[member.ID]; ok {
			ids = append(ids, member.ID)
		}
	}
	return ids
}
