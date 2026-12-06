package process

import (
	"slices"
	"strings"
)

const operatorContractVersion = 2

// arguments is the one caller projection shared by preflight and execution.
// Inner reserved-looking keys remain ordinary data inside parameters.
func (s *taskScope) arguments() map[string]any {
	if s.childArguments == nil {
		if s.request.Parameters == nil {
			s.request.Parameters = map[string]any{}
		}
		s.childArguments = map[string]any{"task": s.request.Task, "parameters": s.request.Parameters}
	}
	return s.childArguments
}

func requiredPath(path string) ([]string, error) {
	parts := strings.Split(path, ".")
	for _, key := range parts {
		if !pathKey.MatchString(key) {
			return nil, failure("invalid_proposal", "invalid required argument path: "+path)
		}
	}
	if parts[0] != "parameters" && (parts[0] != "task" || len(parts) != 1) {
		return nil, failure("invalid_proposal", "required path must select task or parameters data: "+path)
	}
	return parts, nil
}

func requiredPaths(parameters map[string]string) error {
	for path := range parameters {
		if _, err := requiredPath(path); err != nil {
			return err
		}
	}
	return nil
}

func requiredInput(parameters map[string]string, arguments map[string]any) (string, error) {
	if err := requiredPaths(parameters); err != nil {
		return "", err
	}
	paths := make([]string, 0, len(parameters))
	for path := range parameters {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		parts, err := requiredPath(path)
		if err != nil {
			return "", err
		}
		var value any = arguments
		for _, key := range parts {
			object, ok := value.(map[string]any)
			if !ok {
				return "", failure("invalid_argument_shape", "required path crosses non-object data: "+path)
			}
			value, ok = object[key]
			if !ok {
				return path, nil
			}
		}
	}
	return "", nil
}

func needsInput(path string) map[string]any {
	return map[string]any{"outcome": "needs_input", "explanation": "Provide required parameter: " + path}
}

// Native Load validates binding syntax. Operator admission additionally excludes
// impossible argument roots/suffixes, without demanding optional branch data.
func taskArgumentBindings(value any) error {
	switch x := value.(type) {
	case map[string]any:
		if x["source"] == "argument" {
			path, _ := x["path"].(string)
			_, err := requiredPath(path)
			return err
		}
		for _, value := range x {
			if err := taskArgumentBindings(value); err != nil {
				return err
			}
		}
	case []any:
		for _, value := range x {
			if err := taskArgumentBindings(value); err != nil {
				return err
			}
		}
	}
	return nil
}
