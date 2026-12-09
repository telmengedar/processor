package process

// BindingSite is one place in a decoded step that can hold a binding value, with the sources legal there.
type BindingSite struct {
	Field     string
	Entry     string
	Value     any
	Exports   bool
	Exception bool
	item      *ContextItem
}

// BindingSites lists, in fixed order, every place in step that can hold a binding value: input, output, exports, then each context value.
func BindingSites(step Step) []BindingSite {
	sites := []BindingSite{
		{Field: "input", Value: step.Input, Exception: true},
		{Field: "output", Value: step.Output, Exception: true},
		{Field: "exports", Value: step.Exports, Exports: true, Exception: true},
	}
	for i := range step.Context {
		item := &step.Context[i]
		sites = append(sites, BindingSite{Field: "context", Entry: item.Key, Value: item.Value, item: item})
	}
	return sites
}
