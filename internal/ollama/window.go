package ollama

import (
	"net/http"
	"strings"
)

const contextRefusalPrefix = "the prompt is longer than the context length currently available to the model"

func exceedsContext(status int, message string) bool {
	return status == http.StatusBadRequest && strings.HasPrefix(message, contextRefusalPrefix)
}
