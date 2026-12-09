package process

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Position is where a member sits on its revision's canvas; only the revision's layout node stores it.
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// UnmarshalJSON refuses a position that lacks an x or a y or names anything else.
func (p *Position) UnmarshalJSON(data []byte) error {
	var fields struct {
		X *float64 `json:"x"`
		Y *float64 `json:"y"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&fields); err != nil {
		return err
	}
	if fields.X == nil || fields.Y == nil {
		return errors.New("a position needs an x and a y")
	}
	*p = Position{X: *fields.X, Y: *fields.Y}
	return nil
}
