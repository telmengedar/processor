package process

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/telmengedar/processor/internal/completion"
	"github.com/telmengedar/processor/internal/loop"
)

type recallRows struct {
	rows     []loop.Candidate
	replaced map[*string]bool
}

type recallText struct {
	owner *recallRows
	text  *string
	rank  int
	entry Withheld
}

func newRecallRows(candidates []loop.Candidate) *recallRows {
	return &recallRows{rows: slices.Clone(candidates), replaced: map[*string]bool{}}
}

func (r *recallRows) MarshalJSON() ([]byte, error) { return json.Marshal(r.rows) }

func (r *recallRows) texts() []recallText {
	texts := []recallText{}
	for rank := range r.rows {
		row := &r.rows[rank]
		for _, part := range []struct {
			name string
			text *string
		}{{"content", &row.Content}, {"substance", &row.Substance}} {
			if !r.replaced[part.text] && len(withheldNotice(part.name, len(*part.text))) < len(*part.text) {
				texts = append(texts, recallText{owner: r, text: part.text, rank: rank, entry: Withheld{ID: row.ID, Part: part.name, Bytes: len(*part.text), text: *part.text}})
			}
		}
	}
	return texts
}

func withheldNotice(part string, size int) string {
	return fmt.Sprintf("[not shown: the %s of this node, %d bytes, does not fit in this run; reading the node again is unlikely to fit either]", part, size)
}

func carriedRecalls(value any) (holders []*recallRows, calls []*selectedCall) {
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case *recallRows:
			if !slices.Contains(holders, x) {
				holders = append(holders, x)
			}
		case *capability:
			if nested, _ := carriedRecalls(x.call.observed); len(nested) > 0 {
				calls = append(calls, x.call)
				walk(x.call.observed)
			}
		case map[string]any:
			for _, key := range slices.Sorted(maps.Keys(x)) {
				walk(x[key])
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		}
	}
	walk(value)
	return holders, calls
}

func withholdRows(holders []*recallRows, calls []*selectedCall, fits func() (bool, error)) ([]Withheld, bool, error) {
	texts := []recallText{}
	for _, holder := range holders {
		texts = append(texts, holder.texts()...)
	}
	slices.SortStableFunc(texts, func(a, b recallText) int {
		return cmp.Or(cmp.Compare(b.entry.Bytes, a.entry.Bytes), cmp.Compare(b.rank, a.rank))
	})
	withheld := []Withheld{}
	for _, text := range texts {
		*text.text = withheldNotice(text.entry.Part, text.entry.Bytes)
		text.owner.replaced[text.text] = true
		withheld = append(withheld, text.entry)
		for _, call := range calls {
			call.Result, _ = json.Marshal(call.observed)
		}
		fitted, err := fits()
		if err != nil || fitted {
			return withheld, fitted, err
		}
	}
	return nil, false, nil
}

func ownRecalls(value any) any {
	switch x := value.(type) {
	case *recallRows:
		own := newRecallRows(x.rows)
		for i := range x.rows {
			own.replaced[&own.rows[i].Content] = x.replaced[&x.rows[i].Content]
			own.replaced[&own.rows[i].Substance] = x.replaced[&x.rows[i].Substance]
		}
		return own
	case *capability:
		call := *x.call
		call.observed = ownRecalls(call.observed)
		if holders, _ := carriedRecalls(call.observed); len(holders) > 0 {
			call.Result, _ = json.Marshal(call.observed)
		}
		return &capability{token: x.token, phase: x.phase, call: &call}
	case map[string]any:
		own := map[string]any{}
		for key, item := range x {
			own[key] = ownRecalls(item)
		}
		return own
	case []any:
		own := make([]any, len(x))
		for i, item := range x {
			own[i] = ownRecalls(item)
		}
		return own
	default:
		return value
	}
}

func markStillShown(withheld []Withheld, received []completion.Message) {
	for i := range withheld {
		encoded, _ := json.Marshal(withheld[i].text)
		escaped := string(encoded[1 : len(encoded)-1])
		for _, message := range received {
			if strings.Contains(message.Content, withheld[i].text) || strings.Contains(message.Content, escaped) {
				withheld[i].StillShown = true
			}
		}
	}
}
