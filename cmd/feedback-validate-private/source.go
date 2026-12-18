package main

import (
	"embed"
	"errors"
	"github.com/telmengedar/processor/internal/process"
	"strings"
)

//go:embed validate.py
var validatorAssets embed.FS

func codeBody(b process.Blueprint, symbol string) (string, error) {
	count := 0
	source := ""
	for _, n := range b.Nodes {
		if n.Symbol == symbol {
			count++
			var ok bool
			source, ok = n.Body.(string)
			if !ok || n.Type != "process-step-code" {
				return "", errors.New("codec_source")
			}
		}
	}
	if count != 1 || source == "" {
		return "", errors.New("codec_source")
	}
	return source, nil
}

// frozenFunction extracts one complete top-level function from compiled public
// source. Cardinality and its next top-level boundary are checked; no caller
// input is executable source, and common definitions are never duplicated.
func frozenFunction(source, name string) (string, error) {
	prefix := "def " + name + "("
	lines := strings.Split(source, "\n")
	start, end, count := -1, len(lines), 0
	for i, line := range lines {
		if strings.HasPrefix(line, prefix) {
			count++
			start = i
		}
	}
	if count != 1 {
		return "", errors.New("codec_source")
	}
	for i := start + 1; i < len(lines); i++ {
		line := lines[i]
		if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "#") {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n") + "\n", nil
}
func compiledSource() (string, error) {
	source, err := codeBody(process.FeedbackConsolidation(), "consolidation_code")
	if err != nil {
		return "", err
	}
	// Remove the published P5 dispatch wrapper before adding our own fixed entry.
	at := strings.Index(source, "\ndef execute(c): return eval(c.pop('_entry'))")
	if at < 0 {
		return "", errors.New("codec_source")
	}
	source = source[:at] + "\n"
	ingest, err := codeBody(process.FeedbackIngest(), "feedback_code")
	if err != nil {
		return "", err
	}
	for _, name := range []string{"emitted_bytes", "node_bytes", "text_page_key", "native_json", "native_bytes", "key_of", "feedback_items", "validate_snapshot"} {
		part, e := frozenFunction(ingest, name)
		if e != nil {
			return "", e
		}
		source += "\n" + part
	}
	guidance, err := codeBody(process.FeedbackGuidance(), "select_code")
	if err != nil {
		return "", err
	}
	for _, name := range []string{"guidance_listing", "guidance_answer"} {
		part, e := frozenFunction(guidance, name)
		if e != nil {
			return "", e
		}
		source += "\n" + part
	}
	body, err := validatorAssets.ReadFile("validate.py")
	if err != nil {
		return "", errors.New("codec_source")
	}
	return source + "\nMAX_TEXT_PAGES=16\n" + string(body), nil
}
