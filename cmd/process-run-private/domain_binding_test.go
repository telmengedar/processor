package main

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/process"
)

func publishedBindingOptions() []options {
	root := "2f8e70edb9e2771e0d9dd51b56f51d49e88debadb34135423e19376db534f5c6"
	return []options{
		{processID: 155579, processHash: "1a985934f467b1bdeb4e6d91751f9f7781a495f94ad987ac524bc8414ca0813f", rootID: 155578, rootHash: root, domainProfile: "setup-v1", domainSchema: "6fc48f20ec568535523c81ae1a1356282ae6f687f315249da4c3148ea06c911d", deadline: time.Second, calls: 1},
		{processID: 155585, processHash: "0dea214da9efee433c3bbbdcf6e7d3d3c7233f0ea6cc86bbfd2396c0798817b0", rootID: 155578, rootHash: root, domainProfile: "ingest-v2", domainSchema: "6fc48f20ec568535523c81ae1a1356282ae6f687f315249da4c3148ea06c911d", deadline: time.Second, calls: 1},
		{processID: 155891, processHash: "2e3599b1b9fbc8b192b5b4ed5765a381e8ab8f40dd98c18cf6aa1371cd20129d", rootID: 155578, rootHash: root, domainProfile: "consolidation-v2", domainSchema: "6fc48f20ec568535523c81ae1a1356282ae6f687f315249da4c3148ea06c911d", deadline: time.Second, calls: 1},
		{processID: 155677, processHash: "61ec05760582746a41298de452a66f178e560c52d232f82c286326d3699b480e", rootID: 155578, rootHash: root, domainProfile: "guidance-v2", domainSchema: "6fc48f20ec568535523c81ae1a1356282ae6f687f315249da4c3148ea06c911d", deadline: time.Second, calls: 1},
	}
}
func publishedBindingArgs(o options) []string {
	return []string{"--process-id", strconv.FormatInt(o.processID, 10), "--memory-root-id", strconv.FormatInt(o.rootID, 10), "--process-sha256", o.processHash, "--memory-root-sha256", o.rootHash, "--deadline", "1s", "--max-model-calls", "1", "--domain-profile", o.domainProfile, "--domain-schema-sha256", o.domainSchema}
}

func TestDomainPublishedLiteralBindingsAccepted(t *testing.T) {
	expected := publishedBindingOptions()
	if len(compiledDomainBindings) != 4 {
		t.Fatal("published table cardinality")
	}
	for _, o := range expected {
		if !validDomainBinding(o, compiledDomainBindings) {
			t.Fatalf("published tuple refused %s", o.domainProfile)
		}
		input := &unreadPrivateInput{}
		var out bytes.Buffer
		commandWithGuard(context.Background(), publishedBindingArgs(o), input, &out, func() error { return nil })
		if input.reads != 1 || strings.Contains(out.String(), "pin_refused") {
			t.Fatal("actual command did not admit published tuple before strict input refusal")
		}
		duplicate := append([]domainBinding(nil), compiledDomainBindings...)
		duplicate = append(duplicate, domainBinding{o.processID, o.processHash, o.rootID, o.rootHash, o.domainProfile})
		if validDomainBinding(o, duplicate) {
			t.Fatal("published duplicate accepted")
		}
	}
}
func TestDomainPublishedLiteralBindingMismatchesUnread(t *testing.T) {
	for _, o := range publishedBindingOptions() {
		for _, change := range []func(*options){
			func(o *options) { o.processID++ }, func(o *options) { o.rootID += 100000 }, func(o *options) { o.processHash = strings.Repeat("0", 64) }, func(o *options) { o.rootHash = strings.Repeat("0", 64) }, func(o *options) { o.domainSchema = strings.Repeat("0", 64) }, func(o *options) {
				if o.domainProfile == "setup-v1" {
					o.domainProfile = "guidance-v1"
				} else {
					o.domainProfile = "setup-v1"
				}
			},
		} {
			bad := o
			change(&bad)
			if validDomainBinding(bad, compiledDomainBindings) {
				t.Fatal("mismatched published tuple accepted")
			}
			in := &unreadPrivateInput{}
			var out bytes.Buffer
			if commandWithGuard(context.Background(), publishedBindingArgs(bad), in, &out, func() error { return nil }) != 1 || in.reads != 0 || !strings.Contains(out.String(), "pin_refused") {
				t.Fatal("mismatched tuple reached input")
			}
			graph, _ := fixture(t)
			model := &fakeModel{}
			r := execute(context.Background(), bad, process.Request{}, graph, model, boot.LimitsConfig{})
			if !r.Hold || r.NativeErrorCode != "pin_refused" || graph.processReads != 0 || graph.writes != 0 || model.calls != 0 {
				t.Fatal("mismatched tuple reached native effects")
			}
		}
	}
}

func TestDomainSupersededConsolidationPinUnread(t *testing.T) {
	o := publishedBindingOptions()[2]
	o.processID = 155621
	o.processHash = "09803bea3eba8b5244544f46442ee5da6f4ec0ac1a37489e0b3ea7285ebf6c18"
	in := &unreadPrivateInput{}
	var out bytes.Buffer
	if commandWithGuard(context.Background(), publishedBindingArgs(o), in, &out, func() error { return nil }) != 1 || in.reads != 0 || !strings.Contains(out.String(), "pin_refused") {
		t.Fatal("superseded consolidation pin reached input")
	}
	graph, _ := fixture(t)
	model := &fakeModel{}
	r := execute(context.Background(), o, process.Request{}, graph, model, boot.LimitsConfig{})
	if !r.Hold || r.NativeErrorCode != "pin_refused" || graph.processReads != 0 || graph.writes != 0 || model.calls != 0 {
		t.Fatal("superseded consolidation pin reached native effects")
	}
}
