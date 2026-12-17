package main

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"time"
)

//go:embed domain.go
var domainSource []byte

//go:embed domain_counters.go
var domainCountersSource []byte

type domainBinding struct {
	processID   int64
	processHash string
	rootID      int64
	rootHash    string
	profile     string
}

var compiledDomainBindings = []domainBinding{
	{155579, "1a985934f467b1bdeb4e6d91751f9f7781a495f94ad987ac524bc8414ca0813f", 155578, "2f8e70edb9e2771e0d9dd51b56f51d49e88debadb34135423e19376db534f5c6", "setup-v1"},
	{155585, "0dea214da9efee433c3bbbdcf6e7d3d3c7233f0ea6cc86bbfd2396c0798817b0", 155578, "2f8e70edb9e2771e0d9dd51b56f51d49e88debadb34135423e19376db534f5c6", "ingest-v2"},
	{155891, "2e3599b1b9fbc8b192b5b4ed5765a381e8ab8f40dd98c18cf6aa1371cd20129d", 155578, "2f8e70edb9e2771e0d9dd51b56f51d49e88debadb34135423e19376db534f5c6", "consolidation-v2"},
	{155677, "61ec05760582746a41298de452a66f178e560c52d232f82c286326d3699b480e", 155578, "2f8e70edb9e2771e0d9dd51b56f51d49e88debadb34135423e19376db534f5c6", "guidance-v2"},
}

func domainSchemaHash() string {
	h := sha256.New()
	h.Write([]byte("processor-private-domain-schema/v1\n"))
	h.Write(domainSource)
	h.Write([]byte{0})
	h.Write(domainCountersSource)
	return fmt.Sprintf("%x", h.Sum(nil))
}
func validDomainBinding(o options, bindings []domainBinding) bool {
	if o.domainProfile == "" && o.domainSchema == "" {
		return true
	}
	if o.domainProfile == "" || o.domainSchema != domainSchemaHash() {
		return false
	}
	if _, ok := domainEnum(o.domainProfile, "setup-v1", "ingest-v1", "consolidation-v1", "guidance-v1", "ingest-v2", "consolidation-v2", "guidance-v2"); !ok {
		return false
	}
	seen := make(map[domainBinding]bool, len(bindings))
	matched := false
	for _, b := range bindings {
		pin := options{processID: b.processID, processHash: b.processHash, rootID: b.rootID, rootHash: b.rootHash, calls: 1, deadline: time.Second}
		if !pin.valid() {
			return false
		}
		if _, ok := domainEnum(b.profile, "setup-v1", "ingest-v1", "consolidation-v1", "guidance-v1", "ingest-v2", "consolidation-v2", "guidance-v2"); !ok {
			return false
		}
		key := b
		key.profile = ""
		if seen[key] {
			return false
		}
		seen[key] = true
		if b.processID == o.processID && b.processHash == o.processHash && b.rootID == o.rootID && b.rootHash == o.rootHash && b.profile == o.domainProfile {
			matched = true
		}
	}
	return matched
}
