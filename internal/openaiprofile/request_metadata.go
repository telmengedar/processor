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

// OmitsSampling reports whether requests leave out temperature and top_p; false for a nil profile.
func (p *Profile) OmitsSampling() bool { return p != nil && p.omitSampling }

func (p *Profile) RefusalClass(status int, code string) string {
	for _, rule := range p.refusals {
		if status == rule.status && code == rule.code {
			return rule.class
		}
	}
	return ""
}
