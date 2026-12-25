package setup

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

const divoidHost = "Backend.Host.dll"

func newDiVoidKey() string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 37)
	for i := range b {
		if i == 12 {
			b[i] = '.'
			continue
		}
		n, e := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if e != nil {
			panic("secure randomness unavailable")
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b)
}

type receiptOutput struct {
	data     []byte
	overflow bool
}

func (w *receiptOutput) Write(p []byte) (int, error) {
	n := len(p)
	if len(w.data)+n > 8192 {
		w.overflow = true
		return n, nil
	}
	w.data = append(w.data, p...)
	return n, nil
}

func ensureOwnerPrincipal(ctx context.Context, input BootstrapInput) (BootstrapReceipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dotnet", divoidHost, "ensure-key", "--name", "processor-"+input.Instance, "--permissions", "read,write", "--key-file", filepath.Join(input.Directory, "divoid-key"))
	cmd.Env = input.Environment
	var output receiptOutput
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if cmd.Run() != nil || output.overflow {
		return BootstrapReceipt{}, ErrState
	}
	var receipt struct {
		Outcome     string   `json:"outcome"`
		UserID      int64    `json:"userId"`
		APIKeyID    int64    `json:"apiKeyId"`
		KeyID       string   `json:"keyId"`
		Permissions []string `json:"permissions"`
	}
	if json.Unmarshal(output.data, &receipt) != nil || receipt.UserID <= 0 || receipt.APIKeyID <= 0 || (receipt.Outcome != "created" && receipt.Outcome != "verified") {
		return BootstrapReceipt{}, ErrState
	}
	key, e := (Store{Dir: input.Directory}).secret("divoid-key")
	if e != nil || len(key) != 37 || receipt.KeyID != key[:12] || len(receipt.Permissions) != 2 {
		return BootstrapReceipt{}, ErrState
	}
	perms := map[string]bool{}
	for _, p := range receipt.Permissions {
		perms[p] = true
	}
	if !perms["read"] || !perms["write"] {
		return BootstrapReceipt{}, ErrState
	}
	return BootstrapReceipt{Instance: input.Instance, Principal: receipt.UserID}, nil
}

func selectedRoot(ctx context.Context, g Graph, state State) (State, error) {
	value, present := os.LookupEnv("PROCESSOR_WORKFLOW_ROOT")
	if !present {
		return state, nil
	}
	id, e := strconv.ParseInt(value, 10, 64)
	if e != nil || id <= 0 {
		return State{}, ErrState
	}
	if id == state.Root {
		return state, nil
	}
	node, e := g.Read(ctx, id)
	if e != nil || node.ID != id || node.Owner != state.Principal || node.Name == "" || node.Type == "" {
		return State{}, ErrState
	}
	state.Root, state.RootName, state.RootType = id, node.Name, node.Type
	return state, nil
}
