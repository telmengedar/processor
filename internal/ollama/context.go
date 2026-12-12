package ollama

import (
	"fmt"

	"github.com/telmengedar/processor/internal/completion"
)

// WithContextTokens snapshots exact-model token windows, leaving unlisted models on the endpoint default.
func (c *Client) WithContextTokens(counts map[string]int) (*Client, error) {
	selected := *c
	selected.contextTokens = make(map[string]int, len(counts))
	for id, count := range counts {
		if completion.ModelID(id).Validate() != nil || count <= 0 {
			return nil, fmt.Errorf("ollama context tokens require exact model IDs and positive integer counts")
		}
		selected.contextTokens[id] = count
	}
	return &selected, nil
}
