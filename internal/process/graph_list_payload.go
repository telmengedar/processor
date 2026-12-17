package process

import (
	"encoding/json"
	"fmt"
)

// DefaultGraphListResultBytesCeiling limits explicitly authored graphList results to 1 MiB.
const DefaultGraphListResultBytesCeiling = 1 << 20

type graphListOrigin struct{ budget int }
type graphListPayload struct {
	data   any
	origin *graphListOrigin
}

func (p *graphListPayload) MarshalJSON() ([]byte, error) { return json.Marshal(p.data) }

func graphListExportSkeleton(value any) (any, error) {
	totals := map[*graphListOrigin]int{}
	var ordinary func(any) (any, error)
	ordinary = func(value any) (any, error) {
		switch v := value.(type) {
		case *graphListPayload:
			if v == nil || v.origin == nil || v.origin.budget <= 0 {
				return nil, fmt.Errorf("invalid graph listing payload")
			}
			raw, err := json.Marshal(v.data)
			if err != nil {
				return nil, err
			}
			if len(raw) > v.origin.budget-totals[v.origin] {
				return nil, fmt.Errorf("graph listing aliases exceed issued result budget")
			}
			totals[v.origin] += len(raw)
			return nil, nil
		case map[string]any:
			result := map[string]any{}
			for k, item := range v {
				copied, err := ordinary(item)
				if err != nil {
					return nil, err
				}
				result[k] = copied
			}
			return result, nil
		case []any:
			result := make([]any, len(v))
			for i, item := range v {
				copied, err := ordinary(item)
				if err != nil {
					return nil, err
				}
				result[i] = copied
			}
			return result, nil
		default:
			return value, nil
		}
	}
	return ordinary(value)
}

func deterministicExportBytes(value any) (int, error) {
	skeleton, err := graphListExportSkeleton(value)
	if err != nil {
		return 0, err
	}
	if _, err := json.Marshal(skeleton); err != nil {
		return 0, err
	}
	return transportBytes(skeleton), nil
}

func validateGraphListReturn(value any) error {
	_, err := graphListExportSkeleton(value)
	if err != nil {
		return failure("transport_bound", err.Error())
	}
	return nil
}

func materializeGraphListPayload(value any) any {
	switch v := value.(type) {
	case *graphListPayload:
		return materializeGraphListPayload(v.data)
	case map[string]any:
		result := map[string]any{}
		for k, item := range v {
			result[k] = materializeGraphListPayload(item)
		}
		return result
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			result[i] = materializeGraphListPayload(item)
		}
		return result
	default:
		return value
	}
}

// retainedModelBytes applies the existing issued-origin and alias validation
// while charging ordinary retained state and native null placeholders in full.
func retainedModelBytes(value any) (int, error) {
	return deterministicExportBytes(value)
}

func containsGraphListPayload(value any) bool {
	switch v := value.(type) {
	case *graphListPayload:
		return true
	case map[string]any:
		for _, item := range v {
			if containsGraphListPayload(item) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if containsGraphListPayload(item) {
				return true
			}
		}
	}
	return false
}
