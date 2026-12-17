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

var compiledDomainBindings = []domainBinding{}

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
	if _, ok := domainEnum(o.domainProfile, "setup-v1", "ingest-v1", "consolidation-v1", "guidance-v1", "ingest-v2", "consolidation-v2"); !ok {
		return false
	}
	seen := make(map[domainBinding]bool, len(bindings))
	matched := false
	for _, b := range bindings {
		pin := options{processID: b.processID, processHash: b.processHash, rootID: b.rootID, rootHash: b.rootHash, calls: 1, deadline: time.Second}
		if !pin.valid() {
			return false
		}
		if _, ok := domainEnum(b.profile, "setup-v1", "ingest-v1", "consolidation-v1", "guidance-v1", "ingest-v2", "consolidation-v2"); !ok {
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
