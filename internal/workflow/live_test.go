package workflow_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/telmengedar/processor/internal/workflow"
)

func TestOnlyEightRunsAtOnceGetAPlaceWithoutACallerAndAnEndedOneGivesItsPlaceBackOnce(t *testing.T) {
	t.Parallel()
	runs := workflow.NewRuns(&captureStore{}, 1, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	supervise := func(id string) (func() bool, func()) { return runs.Supervise(id, func(error) {}) }
	var first func()
	for i := range 8 {
		leave, ended := supervise(strconv.Itoa(i))
		if !leave() {
			t.Fatalf("run %d got no place", i)
		}
		if i == 0 {
			first = ended
		}
	}
	ninth, _ := supervise("ninth")
	if ninth() {
		t.Fatal("a ninth run got a place")
	}

	first()
	first()

	tenth, _ := supervise("tenth")
	eleventh, _ := supervise("eleventh")
	if !tenth() {
		t.Fatal("the place of an ended run was not free again")
	}
	if eleventh() {
		t.Fatal("ending a run twice freed two places")
	}
}

func TestStopCancelsOnlyARunThatIsStillSupervised(t *testing.T) {
	t.Parallel()
	runs := workflow.NewRuns(&captureStore{}, 1, nil)
	t.Cleanup(func() { runs.Close(context.Background()) })
	cause := errors.New("stop")
	var got []error
	_, ended := runs.Supervise("a", func(err error) { got = append(got, err) })

	first, second, other := runs.Stop("a", cause), runs.Stop("a", cause), runs.Stop("b", cause)
	ended()
	after := runs.Stop("a", cause)

	if !first || !second || other || after || len(got) != 2 || got[0] != cause {
		t.Fatalf("stop answered %v %v %v %v with causes %v", first, second, other, after, got)
	}
}
