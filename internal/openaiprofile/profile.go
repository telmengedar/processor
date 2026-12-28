package openaiprofile

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

type Profile struct {
	auth            string
	metadata        map[string]string
	correlationKey  string
	reasoningEffort string
	refusals        []refusalRule
	omitSampling    bool
}

func (*Profile) String() string   { return "OpenAI profile" }
func (*Profile) GoString() string { return "OpenAI profile" }

func Parse(raw string) (*Profile, error) {
	bad := fmt.Errorf("invalid OpenAI profile")
	if ValidateJSON([]byte(raw), false) != nil {
		return nil, bad
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil || fields == nil {
		return nil, bad
	}
	p := &Profile{}
	var version int
	for key, value := range fields {
		if string(value) == "null" && key != "reasoningEffort" {
			return nil, bad
		}
		var err error
		switch key {
		case "version":
			err = json.Unmarshal(value, &version)
		case "auth":
			err = json.Unmarshal(value, &p.auth)
			if p.auth != "none" && p.auth != "bearer" {
				return nil, bad
			}
		case "metadata":
			var entries map[string]json.RawMessage
			if json.Unmarshal(value, &entries) != nil || entries == nil {
				return nil, bad
			}
			p.metadata = make(map[string]string, len(entries))
			for k, v := range entries {
				var s string
				if k == "" || string(v) == "null" || json.Unmarshal(v, &s) != nil {
					return nil, bad
				}
				p.metadata[k] = s
			}
		case "correlationKey":
			err = json.Unmarshal(value, &p.correlationKey)
			if strings.TrimSpace(p.correlationKey) == "" {
				return nil, bad
			}
		case "reasoningEffort":
			if string(value) != "null" {
				err = json.Unmarshal(value, &p.reasoningEffort)
				if !profileLiteral(p.reasoningEffort) {
					return nil, bad
				}
			}
		case "sampling":
			var sampling string
			err = json.Unmarshal(value, &sampling)
			if sampling != "none" {
				return nil, bad
			}
			p.omitSampling = true
		case "refusals":
			var rules []map[string]json.RawMessage
			if json.Unmarshal(value, &rules) != nil {
				return nil, bad
			}
			seen := map[string]bool{}
			for _, fields := range rules {
				var rule refusalRule
				if len(fields) != 3 || json.Unmarshal(fields["status"], &rule.status) != nil || json.Unmarshal(fields["code"], &rule.code) != nil || json.Unmarshal(fields["class"], &rule.class) != nil {
					return nil, bad
				}
				if rule.status < 400 || rule.status > 599 || strings.TrimSpace(rule.code) == "" || rule.class != "budget_refused" && rule.class != "rate_limited" {
					return nil, bad
				}
				id := fmt.Sprintf("%d:%s", rule.status, rule.code)
				if seen[id] {
					return nil, bad
				}
				seen[id] = true
				p.refusals = append(p.refusals, rule)
			}
		default:
			return nil, bad
		}
		if err != nil {
			return nil, bad
		}
	}
	if version != 1 {
		return nil, bad
	}
	if _, exists := p.metadata[p.correlationKey]; p.correlationKey != "" && exists {
		return nil, bad
	}
	return p, nil
}

func profileLiteral(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func (p *Profile) Validate(baseURL, apiKey string) error {
	if p == nil {
		return nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(baseURL, "#") || strings.ContainsFunc(baseURL, unicode.IsControl) || strings.TrimSpace(baseURL) != baseURL {
		return fmt.Errorf("invalid profiled OpenAI endpoint")
	}
	if p.auth == "none" && apiKey != "" || p.auth == "bearer" && apiKey == "" || strings.ContainsFunc(apiKey, func(r rune) bool { return r < 32 || r == 127 || r > 255 }) {
		return fmt.Errorf("invalid profiled OpenAI credentials")
	}
	return nil
}
