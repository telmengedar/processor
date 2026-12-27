package process

import (
	"bytes"
	"sync"
)

type Python struct {
	RequireNonDumpable bool
	Sandbox            string
	scriptExecutable   string
	scriptLibraries    []string
	startFailed        bool
}

type cappedOutput struct {
	mu       sync.Mutex
	data     bytes.Buffer
	limit    int
	exceeded bool
	kill     func()
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	remaining := w.limit - w.data.Len()
	if len(p) > remaining {
		_, _ = w.data.Write(p[:remaining])
		w.exceeded = true
		w.kill()
		return len(p), nil
	}
	return w.data.Write(p)
}
