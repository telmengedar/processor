package process

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"time"
)

//go:embed script.py
var scriptWrapper string

type ScriptPhase struct {
	Phase     string `json:"phase"`
	Hash      string `json:"hash"`
	Sandbox   string `json:"sandbox"`
	Outcome   string `json:"outcome"`
	ElapsedMS int64  `json:"elapsedMs"`
}

type scriptReply struct {
	Context map[string]any `json:"context"`
	Result  map[string]any `json:"result"`
	Edge    any            `json:"edge"`
	Value   any            `json:"value"`
}

func encodable(value any) error {
	if _, err := json.Marshal(value); err != nil {
		return failure("script_failed", "script context or result is not JSON")
	}
	return nil
}

func scriptInput(input any) (map[string]any, error) {
	if err := encodable(input); err != nil {
		return nil, err
	}
	local, ok := jsonValue(input).(map[string]any)
	if !ok || local == nil {
		return nil, failure("invalid_binding", "script input must resolve to an object")
	}
	if _, exists := local["result"]; exists {
		return nil, failure("invalid_binding", "result is runtime reserved")
	}
	return local, nil
}

func (p Python) script(ctx context.Context, source, phase string, local map[string]any) (scriptReply, error) {
	var reply scriptReply
	if err := encodable(local); err != nil {
		return reply, err
	}
	libraries := p.scriptLibraries
	if libraries == nil {
		raw, err := os.ReadFile("/opt/processor-python/libraries.json")
		if err != nil || json.Unmarshal(raw, &libraries) != nil {
			return reply, unstartable(runtimeMissing)
		}
	}
	body, err := json.Marshal(map[string]any{"source": source, "phase": phase, "context": local, "libraries": libraries, "sandbox": p.mode()})
	if err != nil {
		return reply, failure("invalid_binding", "script input cannot be serialized")
	}
	executable := p.scriptExecutable
	if executable == "" {
		executable = "/opt/processor-python/bin/python3"
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(bounded, executable, "-I", "-c", p.scriptProgram())
	cmd.Env = []string{"LD_LIBRARY_PATH=/opt/processor-python/lib"}
	cmd.Stdin = bytes.NewReader(body)
	kill := configureChild(cmd)
	out := &cappedOutput{limit: 64 << 10, kill: kill}
	diagnostic := &cappedOutput{limit: 8 << 10, kill: kill}
	cmd.Stdout = out
	cmd.Stderr = diagnostic
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	kill()
	if out.exceeded || diagnostic.exceeded {
		return reply, failure("script_output_bound", "script output exceeded byte bound")
	}
	if bounded.Err() != nil {
		return reply, failure("script_timeout", "script invocation deadline expired")
	}
	if err != nil {
		if inputTooDeep(err) {
			return reply, failure("script_failed", "script input is nested too deeply")
		}
		if !bytes.HasPrefix(out.data.Bytes(), []byte("{\"started\":true}")) {
			return reply, unstartable(startFailure(err, diagnostic.data.String()))
		}
		if refusal, ok := notLoaded(err, diagnostic.data.String()); ok && p.mode() == SandboxSealed {
			return reply, refusal
		}
		return reply, failure("script_failed", "script invocation failed")
	}
	decoder := json.NewDecoder(bytes.NewReader(out.data.Bytes()))
	decoder.UseNumber()
	var started struct {
		Started bool `json:"started"`
	}
	if decoder.Decode(&started) != nil || !started.Started {
		return reply, failure("script_failed", "invalid script protocol")
	}
	if phase == "tool" {
		var fields map[string]any
		if decoder.Decode(&fields) != nil || decoder.Decode(new(any)) != io.EOF || len(fields) != 1 {
			return reply, failure("script_failed", "invalid script protocol")
		}
		value, ok := fields["value"]
		if !ok {
			return reply, failure("script_failed", "invalid script protocol")
		}
		return scriptReply{Value: value}, nil
	}
	if decoder.Decode(&reply) != nil || decoder.Decode(new(any)) != io.EOF {
		return reply, failure("script_failed", "invalid script protocol")
	}
	if phase == "execute" {
		if reply.Context == nil {
			return reply, failure("invalid_execute", "execute context must be an object")
		}
		if err = encodable(reply.Context); err != nil {
			return reply, err
		}
		mode, _ := reply.Result["mode"].(string)
		if mode == "continue" && len(reply.Result) == 1 {
			return reply, nil
		}
		if mode != "result" || len(reply.Result) != 2 {
			return reply, failure("invalid_execute", "execute must return a tagged result or continue")
		}
		if _, ok := reply.Result["value"]; !ok {
			return reply, failure("invalid_execute", "execute result value missing")
		}
		if err = encodable(reply.Result["value"]); err != nil {
			return reply, err
		}
	} else if reply.Edge != nil {
		name, ok := reply.Edge.(string)
		if !ok || !pathKey.MatchString(name) {
			return reply, failure("invalid_transition", "traversal must return an edge name or null")
		}
	}
	return reply, nil
}

func namedEdge(edges []Edge, name any) (Edge, error) {
	for _, edge := range edges {
		t, _, _ := transition(edge)
		if name == nil && t.Default || name != nil && t.Name == name {
			return edge, nil
		}
	}
	if name == nil {
		return Edge{}, nil
	}
	return Edge{}, failure("invalid_transition", "traversal selected an unknown edge")
}

func (e *Engine) scriptPhase(ctx context.Context, s *Snapshot, step Step, phase string, local map[string]any, trace *Trace) (scriptReply, error) {
	return e.recordedScript(ctx, s.Nodes[step.codeID].Content, s.Hashes[step.codeID], phase, local, trace)
}

func (e *Engine) recordedScript(ctx context.Context, source, hash, phase string, local map[string]any, trace *Trace) (scriptReply, error) {
	started := time.Now()
	reply, err := e.Python.script(ctx, source, phase, local)
	outcome := "completed"
	if err != nil {
		outcome = asError(err, "script_failed").Code
	}
	trace.Script = append(trace.Script, ScriptPhase{Phase: phase, Hash: hash, Sandbox: e.Python.mode(), Outcome: outcome, ElapsedMS: time.Since(started).Milliseconds()})
	return reply, err
}

func (e *Engine) dispatchV2(ctx context.Context, tool Tool, args map[string]any, r *transportRuntime, exposed []int64, trace *Trace) any {
	if tool.source == "" {
		return e.toolV2(ctx, tool, args, r, exposed, trace)
	}
	reply, err := e.recordedScript(ctx, tool.source, Hash(tool.source), "tool", args, trace)
	if err != nil {
		return map[string]any{"ok": false, "error": asError(err, "script_failed")}
	}
	value := map[string]any{"ok": true, "value": reply.Value}
	if e.scope != nil {
		if err := e.scope.captureGrounding(tool, args, value, r); err != nil {
			return map[string]any{"ok": false, "error": err}
		}
	}
	return value
}

func (e *Engine) exception(ctx context.Context, s *Snapshot, request Request, transport *transportRuntime, visits int, last int64, response *Response) {
	if e.scope != nil {
		if err := e.scope.charge(ctx, "exception"); err != nil {
			return
		}
	}
	id := s.Definition.Exception
	step := s.Steps[id]
	started := time.Now()
	trace := Trace{Ordinal: visits + 1, StepID: id, Key: step.Key, Kind: step.Kind, Hash: s.Hashes[id], Exception: true, Outcome: "completed", Context: []Admission{}, Offered: []int64{}}
	transport.exception = map[string]any{"code": "visit_limit", "visits": visits, "maxVisits": visits, "lastStepId": last}
	var output any
	var err error
	if step.Kind == "return" {
		output, err = transport.resolve(step.Output, request.Arguments)
	} else {
		var input any
		input, err = transport.resolve(step.Input, request.Arguments)
		trace.InputHash = hashJSON(input)
		if err == nil {
			var reply scriptReply
			var local map[string]any
			local, err = scriptInput(input)
			if err == nil {
				reply, err = e.scriptPhase(ctx, s, step, "execute", local, &trace)
			}
			if err == nil {
				if reply.Result["mode"] != "result" {
					err = failure("invalid_execute", "exception requires a deterministic result")
				} else {
					output = reply.Result["value"]
				}
			}
		}
	}
	if err == nil {
		object, ok := output.(map[string]any)
		if !ok {
			err = failure("invalid_output", "exception output must be an object")
		} else if err = e.arguments(ctx, s.Definition.Outputs, object, true); err == nil {
			if err = validateGraphListReturn(object); err == nil {
				response.Output = object
			}
		}
	}
	if err != nil {
		trace.Outcome = "failed"
		trace.Error = asError(err, "invalid_output")
	}
	trace.ElapsedMS = time.Since(started).Milliseconds()
	response.Trace = append(response.Trace, trace)
}

const privatePythonBootstrap = `import os as _private_os
try:
    import ctypes as _private_ctypes
    import resource as _private_resource
    _private_resource.setrlimit(_private_resource.RLIMIT_CORE, (0, 0))
    if _private_resource.getrlimit(_private_resource.RLIMIT_CORE) != (0, 0):
        raise RuntimeError()
    _private_libc = _private_ctypes.CDLL(None)
    if _private_libc.prctl(4, 0, 0, 0, 0) != 0:
        raise RuntimeError()
    if _private_libc.prctl(3, 0, 0, 0, 0) != 0:
        raise RuntimeError()
except BaseException:
    _private_os._exit(78)
`

func (p Python) scriptProgram() string {
	if p.RequireNonDumpable {
		return privatePythonBootstrap + scriptWrapper
	}
	return scriptWrapper
}
