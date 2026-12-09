package process

// Position is where a member sits on its revision's canvas; only the revision's layout node stores it.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
