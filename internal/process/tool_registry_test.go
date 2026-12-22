package process

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const registeredSortSource = "def run(args):\n return ','.join(sorted(set(args['items'])))"

func registeredSortTool() Tool {
	items := Schema{Type: "array", Items: &Schema{Type: "string"}}
	return Tool{Version: 2, Name: "unique_sort", Description: "Sort distinct text values.", Schema: Schema{Type: "object", Properties: map[string]Schema{"items": items}, Required: []string{"items"}}}
}

func TestRegisterToolInputBound(t *testing.T) {
	t.Parallel()
	base, _ := json.Marshal(ToolRegistration{Tool: registeredSortTool()})
	padded := func(size int) []byte {
		raw, _ := json.Marshal(ToolRegistration{Tool: registeredSortTool(), Source: strings.Repeat("#", size-len(base))})
		return raw
	}
	if registration, err := DecodeToolRegistration(bytes.NewReader(padded(MaxDefinitionBytes))); err != nil || len(registration.Source) == 0 {
		t.Fatalf("an input of exactly the bound was refused: %v", err)
	}
	for _, size := range []int{MaxDefinitionBytes + 1, 2 * MaxDefinitionBytes} {
		if _, err := DecodeToolRegistration(bytes.NewReader(padded(size))); asError(err, "").Code != "invalid_registration" {
			t.Fatalf("an input of %d bytes was accepted: %v", size, err)
		}
	}
}

func TestDecodeToolRegistrationRefusesMalformedInput(t *testing.T) {
	t.Parallel()
	valid, _ := json.Marshal(ToolRegistration{Tool: registeredSortTool(), Source: registeredSortSource})
	registration, err := DecodeToolRegistration(bytes.NewReader(valid))
	if err != nil || registration.Tool.Name != "unique_sort" || registration.Source != registeredSortSource {
		t.Fatalf("a valid registration was refused: %v", err)
	}
	tool := `"tool":{"version":2,"name":"a","description":"a","schema":{"type":"object","additionalProperties":false}}`
	for name, input := range map[string][]byte{
		"unknown":               []byte(`{` + tool + `,"source":"x","extra":1}`),
		"repeated":              append(append([]byte{}, valid...), valid...),
		"empty":                 nil,
		"duplicate top key":     []byte(`{` + tool + `,"source":"x","source":"y"}`),
		"duplicate nested key":  []byte(`{"tool":{"version":2,"version":2,"name":"a","description":"a","schema":{"type":"object"}},"source":"x"}`),
		"invalid UTF-8 source":  []byte(`{` + tool + `,"source":"x` + "\xff" + `"}`),
		"invalid UTF-8 name":    []byte(`{"tool":{"version":2,"name":"a` + "\xff" + `","description":"a","schema":{"type":"object"}},"source":"x"}`),
		"invalid UTF-8 trailer": []byte(`{` + tool + `,"source":"x"}` + "\xff"),
	} {
		if _, err := DecodeToolRegistration(bytes.NewReader(input)); asError(err, "").Code != "invalid_registration" {
			t.Fatalf("%s input was accepted: %v", name, err)
		}
	}
}

func TestDecodeToolRegistrationRefusesUnpairedSurrogateEscapesAndKeepsValidPairs(t *testing.T) {
	t.Parallel()
	registration := func(name, description, source string) []byte {
		return []byte(`{"tool":{"version":2,"name":"` + name + `","description":"` + description + `","schema":{"type":"object","additionalProperties":false}},"source":"` + source + `"}`)
	}
	for name, escape := range map[string]string{
		"a lone high surrogate is refused":                          `\ud800`,
		"a lone low surrogate is refused":                           `\udcff`,
		"a reversed pair is refused":                                `\ude00\ud83d`,
		"a high surrogate at the end of the string is refused":      `x\ud83d`,
		"a high surrogate before a plain escape is refused":         `\ud83d\n`,
		"a high surrogate before a non-surrogate escape is refused": `\ud83d\u0041`,
		"upper-case hex digits are refused":                         `\uD800`,
		"a pair followed by a lone low surrogate is refused":        `\ud83d\ude00\ude00`,
		"an escaped backslash does not hide a following lone one":   `\\\ud800`,
		"the first low surrogate 0xDC00 alone is refused":           `\udc00`,
		"the last low surrogate 0xDFFF alone is refused":            `\udfff`,
		"the last high surrogate 0xDBFF alone is refused":           `\udbff`,
		"a high surrogate followed by 0xE000 is refused":            `\ud83d\ue000`,
		"a high surrogate followed by another high is refused":      `\ud83d\ud83d`,
		"a high surrogate followed by 0xDBFF is refused":            `\ud83d\udbff`,
		"an escaped quote does not end the string":                  `\"\ud800`,
		"an escaped quote before a reversed pair is refused":        `\"\ude00\ud83d`,
	} {
		for field, input := range map[string][]byte{
			"source":      registration("a", "a", escape),
			"name":        registration(escape, "a", "x"),
			"description": registration("a", escape, "x"),
		} {
			t.Run(name+" in the "+field, func(t *testing.T) {
				t.Parallel()
				if _, err := DecodeToolRegistration(bytes.NewReader(input)); asError(err, "").Code != "invalid_registration" {
					t.Fatalf("accepted: %v", err)
				}
			})
		}
	}
	for name, test := range map[string]struct{ escape, want string }{
		"a valid pair is kept":                                {`\ud83d\ude00`, "\U0001F600"},
		"an upper-case pair is kept":                          {`\uD83D\uDE00`, "\U0001F600"},
		"a pair between text is kept":                         {`a\ud83d\ude00b`, "a\U0001F600b"},
		"the lowest pair 0xD800 0xDC00 is kept":               {`\ud800\udc00`, "\U00010000"},
		"the highest pair 0xDBFF 0xDFFF is kept":              {`\udbff\udfff`, "\U0010FFFF"},
		"0xD7FF below the surrogates is kept":                 {`\ud7ff`, "\ud7ff"},
		"0xE000 above the surrogates is kept":                 {`\ue000`, "\ue000"},
		"an escaped backslash before hex digits is text":      {`\\dead`, `\dead`},
		"an escaped backslash before a surrogate escape text": {`\\ud800`, `\ud800`},
		"an escaped quote before a valid pair keeps the pair": {`\"\ud83d\ude00`, "\"\U0001F600"},
		"ordinary unicode escapes are decoded":                {`\u00e4\u0041`, "\u00e4A"},
		"a plain escape is decoded":                           {`\n`, "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := DecodeToolRegistration(bytes.NewReader(registration("a", "a", test.escape)))
			if err != nil || got.Source != test.want {
				t.Fatalf("source %q err %v", got.Source, err)
			}
		})
	}
	if got, err := DecodeToolRegistration(bytes.NewReader(registration("a", `\ud83d\ude00`, "x"))); err != nil || got.Tool.Description != "\U0001F600" {
		t.Fatalf("a valid pair in a description was refused: %v", err)
	}
}
