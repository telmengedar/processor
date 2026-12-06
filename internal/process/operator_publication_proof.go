package process

import (
	"context"
	"encoding/json"
	"slices"
)

type publicationMarker struct {
	Version       int    `json:"version"`
	Realm         string `json:"realm"`
	Principal     int64  `json:"principal"`
	Descriptor    Member `json:"descriptor"`
	Process       Member `json:"process"`
	CatalogueHash string `json:"catalogueHash"`
	Generator     Member `json:"generator"`
}

type publicationRepair struct {
	publisher           *taskPublisher
	process             Member
	descriptor          Member
	marker              Member
	descriptorConfirmed bool
	markerConfirmed     bool
}

func (r publicationRepair) details(phase string) map[string]any {
	ids := []int64{}
	unverified := []int64{}
	allocations := []map[string]any{}
	for id, verified := range r.publisher.allocated {
		ids = append(ids, id)
		allocations = append(allocations, map[string]any{"id": id, "identityConfirmed": verified, "role": "definition"})
		if !verified {
			unverified = append(unverified, id)
		}
	}
	for _, entry := range []struct {
		member   Member
		verified bool
	}{{r.descriptor, r.descriptorConfirmed}, {r.marker, r.markerConfirmed}} {
		if entry.member.ID > 0 {
			ids = append(ids, entry.member.ID)
			allocations = append(allocations, map[string]any{"id": entry.member.ID, "identityConfirmed": entry.verified, "role": "control"})
			if !entry.verified {
				unverified = append(unverified, entry.member.ID)
			}
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	slices.Sort(unverified)
	unverified = slices.Compact(unverified)
	return map[string]any{"phase": phase, "allocations": allocations, "repairIds": ids, "unverifiedIds": unverified, "process": r.process, "descriptor": r.descriptor, "marker": r.marker}
}

func (o *Operator) expectedPublication(cap Capability) publicationMarker {
	return publicationMarker{Version: 1, Realm: o.Profile.Realm, Principal: o.Profile.PrincipalID, Descriptor: Member{ID: cap.DescriptorID, SHA256: cap.DescriptorHash}, Process: Member{ID: cap.Process.ID, SHA256: cap.Process.Hash}, CatalogueHash: cap.CatalogueHash, Generator: cap.Generator}
}

func hasRecordLink(edges []Edge, source, target int64) bool {
	for _, edge := range edges {
		if edge.Source == source && edge.Target == target || edge.Target == source && edge.Source == target {
			return true
		}
	}
	return false
}

func (o *Operator) descriptorLinks(ctx context.Context, cap Capability) error {
	links, err := o.Store.Links(ctx, cap.DescriptorID)
	if err != nil || !hasRecordLink(links, cap.DescriptorID, cap.Process.ID) {
		return failure("registry_unavailable", "descriptor process link was not confirmed")
	}
	if cap.Previous > 0 {
		found := false
		for _, edge := range links {
			if edge.Source == cap.DescriptorID && edge.Target == cap.Previous && edge.LinkType == "Unidirectional" && edge.Context == "supersedes" {
				found = true
			}
		}
		if !found {
			return failure("registry_unavailable", "descriptor supersession link was not confirmed")
		}
	}
	return nil
}

func (o *Operator) currentCapability(ctx context.Context, expected Capability) (Capability, error) {
	node, err := o.privateNode(ctx, expected.DescriptorID, o.Profile.RegistryRoot, "process-capability")
	if err != nil || node.Status != "active" || Hash(node.Content) != expected.DescriptorHash {
		return Capability{}, failure("registry_unavailable", "descriptor is not currently active at the confirmed revision")
	}
	cap, err := o.capability(node)
	if err != nil || cap.Process != expected.Process {
		return Capability{}, failure("definition_changed", "descriptor binding changed")
	}
	root, found, rootErr := (operatorGraph{operator: o}).Node(ctx, cap.Process.ID, nil)
	if rootErr != nil || !found || root.Type != "process" || Hash(root.Content) != cap.Process.Hash {
		return Capability{}, failure("definition_changed", "published process root changed")
	}
	if err = o.descriptorLinks(ctx, cap); err != nil {
		return Capability{}, err
	}
	return cap, nil
}

func (o *Operator) validatePublicationMarker(ctx context.Context, id int64, cap Capability) (Member, error) {
	fresh, err := o.currentCapability(ctx, cap)
	if err != nil {
		return Member{}, err
	}
	node, err := o.privateNode(ctx, id, o.Profile.ControlRoot, "process-publication")
	if err != nil || node.Name != "Process publication" || len(node.Content) == 0 || len(node.Content) > 2048 {
		return Member{}, failure("registry_unavailable", "publication confirmation is incomplete or unreadable")
	}
	var marker publicationMarker
	expected := o.expectedPublication(fresh)
	body, _ := json.Marshal(expected)
	if decode(node.Content, &marker) != nil || marker != expected || Hash(node.Content) != Hash(string(body)) {
		return Member{}, failure("registry_unavailable", "publication confirmation binding mismatch")
	}
	links, err := o.Store.Links(ctx, id)
	if err != nil || !hasRecordLink(links, id, cap.DescriptorID) {
		return Member{}, failure("registry_unavailable", "publication confirmation link is unavailable")
	}
	return Member{ID: id, SHA256: Hash(node.Content)}, nil
}

func (o *Operator) publicationProof(ctx context.Context, cap Capability) (Member, bool, error) {
	rows, err := o.Store.TaskRecords(ctx, "process-publication", o.Profile.ControlRoot, cap.DescriptorID, 2)
	if err != nil {
		return Member{}, false, failure("registry_unavailable", "publication confirmation lookup failed")
	}
	if len(rows) > 1 {
		return Member{}, false, failure("registry_unavailable", "publication confirmation is ambiguous")
	}
	if len(rows) == 0 {
		return Member{}, false, nil
	}
	marker, err := o.validatePublicationMarker(ctx, rows[0].ID, cap)
	return marker, err == nil, err
}

func (o *Operator) commitPublication(ctx context.Context, cap Capability, repair *publicationRepair) (Member, error) {
	expected := o.expectedPublication(cap)
	body, _ := json.Marshal(expected)
	repair.marker.SHA256 = Hash(string(body))
	id, err := o.Store.CreateTaskNode(ctx, "process-publication", "Process publication", o.Profile.ControlRoot, 0)
	repair.marker.ID = id
	if err != nil {
		return Member{}, failure("publication_unknown", "publication marker allocation was not confirmed")
	}
	node, err := o.privateNode(ctx, id, o.Profile.ControlRoot, "process-publication")
	if err != nil || node.Name != "Process publication" || node.Content != "" {
		return Member{}, failure("publication_unknown", "publication marker allocation identity is unverified")
	}
	repair.markerConfirmed = true
	if err = o.Store.LinkProcessNodes(ctx, Edge{Source: id, Target: cap.DescriptorID, LinkType: "None"}); err != nil {
		return Member{}, failure("publication_unknown", "publication marker link write was not confirmed")
	}
	links, err := o.Store.Links(ctx, id)
	if err != nil || !hasRecordLink(links, id, cap.DescriptorID) {
		return Member{}, failure("publication_unknown", "publication marker link readback failed")
	}
	if _, err = o.currentCapability(ctx, cap); err != nil {
		return Member{}, err
	}
	writeErr := o.Store.SetProcessContent(ctx, id, string(body))
	marker, readErr := o.validatePublicationMarker(ctx, id, cap)
	if readErr == nil {
		return marker, nil
	}
	if writeErr == nil {
		marker, readErr = o.validatePublicationMarker(ctx, id, cap)
		if readErr == nil {
			return marker, nil
		}
	}
	return Member{}, failure("publication_unknown", "publication marker commit is uncertain; preserve the repair receipt")
}
