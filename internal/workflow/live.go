package workflow

import "context"

// MaxCallerlessRuns is how many runs may go on at once after their caller left.
const MaxCallerlessRuns = 8

type liveRun struct {
	stop       context.CancelCauseFunc
	callerless bool
}

// Supervise keeps stop as the way to stop run id until ended is called; leave takes a place for a run without a caller and reports whether one was free.
func (r *Runs) Supervise(id string, stop context.CancelCauseFunc) (leave func() bool, ended func()) {
	run := &liveRun{stop: stop}
	r.liveMu.Lock()
	defer r.liveMu.Unlock()
	r.live[id] = run
	leave = func() bool {
		r.liveMu.Lock()
		defer r.liveMu.Unlock()
		if r.live[id] != run {
			return true
		}
		if r.callerless == MaxCallerlessRuns {
			return false
		}
		run.callerless = true
		r.callerless++
		return true
	}
	ended = func() {
		r.liveMu.Lock()
		defer r.liveMu.Unlock()
		if r.live[id] != run {
			return
		}
		delete(r.live, id)
		if run.callerless {
			r.callerless--
		}
	}
	return leave, ended
}

// Stop cancels the supervised run id with cause and reports whether this service is executing it.
func (r *Runs) Stop(id string, cause error) bool {
	r.liveMu.Lock()
	defer r.liveMu.Unlock()
	run, ok := r.live[id]
	if ok {
		run.stop(cause)
	}
	return ok
}
