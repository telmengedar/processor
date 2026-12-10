package process

import "bytes"

const (
	maxRepeatUnit  = 256
	minRepeatCount = 5
)

// tailRepeat measures the shortest unit, up to maxRepeatUnit bytes, that repeats back to back at the very end of the reasoning at least minRepeatCount times. It reads the text and keeps nothing of it.
func tailRepeat(reasoning string) *Repeat {
	text := []byte(reasoning)
	for unit := 1; unit <= maxRepeatUnit && unit*minRepeatCount <= len(text); unit++ {
		tail := text[len(text)-unit:]
		count := 1
		for end := len(text) - unit; end >= unit && bytes.Equal(text[end-unit:end], tail); end -= unit {
			count++
		}
		if count >= minRepeatCount {
			return &Repeat{Unit: unit, Count: count}
		}
	}
	return nil
}
