package openaicompat

import (
	"encoding/json"
	"net/http"
)

const contextRefusalCode = "context_length_exceeded"

func exceedsContext(status int, body []byte) bool {
	var e struct {
		Error struct {
			Code any `json:"code"`
		} `json:"error"`
	}
	return status == http.StatusBadRequest && json.Unmarshal(body, &e) == nil && e.Error.Code == contextRefusalCode
}
