package main

type domainCounters struct {
	UnmappedStates    *uint64 `json:"unmappedStates,omitempty"`
	NodesCreated      *uint64 `json:"nodesCreated,omitempty"`
	NodesUpdated      *uint64 `json:"nodesUpdated,omitempty"`
	NodesUnchanged    *uint64 `json:"nodesUnchanged,omitempty"`
	EdgesAdded        *uint64 `json:"edgesAdded,omitempty"`
	EdgesUpdated      *uint64 `json:"edgesUpdated,omitempty"`
	EdgesRemoved      *uint64 `json:"edgesRemoved,omitempty"`
	PlannedJudgements *uint64 `json:"plannedJudgements,omitempty"`
	PlannedApplies    *uint64 `json:"plannedApplies,omitempty"`
	PlannedVisits     *uint64 `json:"plannedVisits,omitempty"`
	RejectedRule1     *uint64 `json:"rejectedRule1,omitempty"`
	RejectedRule2     *uint64 `json:"rejectedRule2,omitempty"`
	FallbackLabels    *uint64 `json:"fallbackLabels,omitempty"`
	ExtractsCreated   *uint64 `json:"extractsCreated,omitempty"`
	ExtractsUpdated   *uint64 `json:"extractsUpdated,omitempty"`
	ExtractsUnchanged *uint64 `json:"extractsUnchanged,omitempty"`
	ExtractsDeleted   *uint64 `json:"extractsDeleted,omitempty"`
}
