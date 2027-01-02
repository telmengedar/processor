package completion

import "fmt"

// StatusError reports the non-success HTTP status a model server answered a request with.
type StatusError struct{ Status int }

func (e *StatusError) Error() string {
	return fmt.Sprintf("model server answered status %d", e.Status)
}
