package ollama

import (
	"encoding/json"
	"io"
	"strings"
)

type reportedError string

func (e reportedError) Error() string { return "the endpoint reported: " + string(e) }

func unreadableReply(text string) bool {
	return strings.HasPrefix(text, "XML syntax error on line ") || strings.HasPrefix(text, "expected element type <")
}

func errorEntry(r io.Reader) string {
	var e wireError
	body, _ := io.ReadAll(io.LimitReader(r, errorBodyBytes))
	_ = json.Unmarshal(body, &e)
	return e.Error
}
