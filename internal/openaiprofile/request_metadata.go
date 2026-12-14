package openaiprofile

import "crypto/rand"

func (p *Profile) RequestMetadata() map[string]string {
	metadata := make(map[string]string, len(p.metadata)+1)
	for k, v := range p.metadata {
		metadata[k] = v
	}
	if p.correlationKey != "" {
		metadata[p.correlationKey] = rand.Text()
	}
	return metadata
}

func (p *Profile) ReasoningEffort() string { return p.reasoningEffort }

func (p *Profile) RefusalClass(status int, code string) string {
	for _, rule := range p.refusals {
		if status == rule.status && code == rule.code {
			return rule.class
		}
	}
	return ""
}
