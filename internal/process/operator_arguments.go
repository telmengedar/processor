package process

import (
	"slices"
	"strings"
)

func (s *taskScope) arguments() map[string]any {
	if s.childArguments == nil {
		if s.request.Parameters == nil {
			s.request.Parameters = map[string]any{}
		}
		s.childArguments = map[string]any{"task": s.request.Task, "parameters": s.request.Parameters}
		if s.operator != nil && s.operator.CallerEnabled() {
			if s.clarifications == nil {
				s.clarifications = map[string]any{"turns": []any{}}
			}
			s.childArguments["clarifications"] = s.clarifications
		}
	}
	return s.childArguments
}

func requiredPath(place, path string, version ...int) ([]string, error) {
	parts := strings.Split(path, ".")
	for _, key := range parts {
		if !pathKey.MatchString(key) {
			return nil, failure("invalid_proposal", place+" is not a valid path")
		}
	}
	if parts[0] != "parameters" && !(len(version) > 0 && version[0] == 3 && parts[0] == "clarifications") && (parts[0] != "task" || len(parts) != 1) {
		return nil, failure("invalid_proposal", "required path must select task or parameters data: "+path)
	}
	return parts, nil
}

func requiredPaths(parameters map[string]string, version ...int) error {
	for path := range parameters {
		if _, err := requiredPath("a key in the proposal's `parameters` list", path, version...); err != nil {
			return err
		}
	}
	return nil
}

func requiredInput(parameters map[string]string, arguments map[string]any, version ...int) (string, error) {
	if err := requiredPaths(parameters, version...); err != nil {
		return "", err
	}
	paths := make([]string, 0, len(parameters))
	for path := range parameters {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		parts, err := requiredPath("a required parameter", path, version...)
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

func taskArgumentBindings(value any, version ...int) error {
	switch x := value.(type) {
	case map[string]any:
		if x["source"] == "argument" {
			path, _ := x["path"].(string)
			_, err := requiredPath("an argument binding in the blueprint", path, version...)
			return err
		}
		for _, value := range x {
			if err := taskArgumentBindings(value, version...); err != nil {
				return err
			}
		}
	case []any:
		for _, value := range x {
			if err := taskArgumentBindings(value, version...); err != nil {
				return err
			}
		}
	}
	return nil
}
