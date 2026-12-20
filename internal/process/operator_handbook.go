package process

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
)

type ArtifactOrigin struct {
	Authority string `json:"authority"`
	ID        int64  `json:"id"`
	SHA256    string `json:"sha256"`
}
type HandbookBinding struct {
	Role   string `json:"role"`
	ID     int64  `json:"id"`
	SHA256 string `json:"sha256"`
}
type HandbookMember struct {
	Role     string         `json:"role"`
	Source   ArtifactOrigin `json:"source"`
	MaxBytes int            `json:"maxBytes"`
}
type HandbookManifest struct {
	AssessmentContract string           `json:"assessmentContract,omitempty"`
	ContractVersion    int              `json:"contractVersion"`
	Implementation     string           `json:"implementation"`
	Sources            []ArtifactOrigin `json:"sources"`
	Members            []HandbookMember `json:"members"`
}

func validOrigin(o ArtifactOrigin) bool {
	raw, err := hex.DecodeString(o.SHA256)
	return o.Authority != "" && o.ID > 0 && err == nil && len(raw) == 32
}
func (o *Operator) materials(ctx context.Context) (map[string]any, error) {
	p := o.Profile
	manifest, err := o.handbookManifest(ctx)
	if err != nil {
		return nil, err
	}
	if manifest.ContractVersion != o.contract() || (manifest.AssessmentContract == "grounding-v1") != o.grounded {
		return nil, failure("invalid_operator_config", "handbook contract changed")
	}
	for _, source := range manifest.Sources {
		if !validOrigin(source) {
			return nil, failure("invalid_operator_config", "invalid release provenance")
		}
	}
	roles := map[string]bool{}
	materials := map[string]any{}
	for _, member := range manifest.Members {
		limit := 0
		switch member.Role {
		case "authoring":
			limit = 8192
		case "tools":
			limit = 4096
		}
		if limit == 0 || roles[member.Role] || member.MaxBytes <= 0 || member.MaxBytes > limit || !validOrigin(member.Source) {
			return nil, failure("invalid_operator_config", "invalid release member role or bounds")
		}
		roles[member.Role] = true
		var binding HandbookBinding
		matches := 0
		for _, candidate := range p.Documentation {
			if candidate.Role == member.Role {
				binding = candidate
				matches++
			}
		}
		if matches != 1 || binding.SHA256 != member.Source.SHA256 {
			return nil, failure("invalid_operator_config", "local handbook role does not match approved release")
		}
		doc, err := o.privateNode(ctx, binding.ID, p.DocumentationRoot, "documentation")
		if err != nil || Hash(doc.Content) != binding.SHA256 || len(doc.Content) > member.MaxBytes || strings.TrimSpace(doc.Content) == "" {
			return nil, failure("invalid_operator_config", "materialized handbook member is missing or changed")
		}
		if member.Role == "authoring" {
			materials["guide"] = doc.Content
		} else {
			var catalogue []Tool
			if decode(doc.Content, &catalogue) != nil || hashJSON(catalogue) != hashJSON(p.Catalogue) {
				return nil, failure("invalid_operator_config", "machine catalogue differs from approved release")
			}
			registry, err := o.readToolRegistry(ctx)
			if err != nil {
				return nil, err
			}
			for _, registered := range registry.eligible() {
				catalogue = append(catalogue, registered.Tool)
			}
			materials["catalogue"] = catalogue
		}
	}
	return materials, nil
}

func (o *Operator) handbookManifest(ctx context.Context) (HandbookManifest, error) {
	p := o.Profile
	if !validOrigin(p.SourceRelease) || p.LocalManifest.SHA256 != p.SourceRelease.SHA256 || p.LocalManifest.ID <= 0 {
		return HandbookManifest{}, failure("invalid_operator_config", "approved release identity is incomplete")
	}
	node, err := o.privateNode(ctx, p.LocalManifest.ID, p.DocumentationRoot, "documentation")
	if err != nil || Hash(node.Content) != p.SourceRelease.SHA256 {
		return HandbookManifest{}, failure("invalid_operator_config", "approved release manifest unavailable or changed in configured realm")
	}
	var manifest HandbookManifest
	var fields map[string]json.RawMessage
	if decode(node.Content, &fields) != nil {
		return HandbookManifest{}, failure("invalid_operator_config", "invalid handbook manifest")
	}
	if value, present := fields["assessmentContract"]; present && string(value) != `"grounding-v1"` {
		return HandbookManifest{}, failure("invalid_operator_config", "unsupported assessment contract")
	}
	if decode(node.Content, &manifest) != nil || manifest.AssessmentContract != "" && (manifest.AssessmentContract != "grounding-v1" || manifest.ContractVersion != 3) || manifest.ContractVersion != 2 && manifest.ContractVersion != 3 || strings.TrimSpace(manifest.Implementation) == "" || len(manifest.Members) != 2 || len(p.Documentation) != 2 || len(manifest.Sources) == 0 {
		return HandbookManifest{}, failure("invalid_operator_config", "unsupported handbook release contract")
	}
	return manifest, nil
}
func (o *Operator) contract() int {
	if o.contractVersion == 3 {
		return 3
	}
	return 2
}
func (o *Operator) CallerEnabled() bool { return o != nil && o.contractVersion == 3 }
func (o *Operator) taskDeclarations() map[string]Declaration {
	m := map[string]Declaration{"task": {Type: "string"}, "parameters": {Type: "object"}}
	if o.CallerEnabled() {
		m["clarifications"] = Declaration{Type: "object"}
	}
	return m
}
