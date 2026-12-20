package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/telmengedar/processor/internal/boot"
	"github.com/telmengedar/processor/internal/divoid"
	"github.com/telmengedar/processor/internal/process"
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, input io.Reader, output, diagnostic io.Writer) int {
	flags := flag.NewFlagSet("process-import", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	bindSymbol := flags.String("bind-member", "", "declared immutable existing member symbol")
	bindID := flags.Int64("bind-id", 0, "existing member ID")
	bindHash := flags.String("bind-sha256", "", "exact existing member content SHA256")
	printOnly := flags.Bool("print", false, "print blueprint without publishing")
	registerTool := flags.Bool("register-tool", false, "register the tool read from standard input")
	retireTool := flags.Int64("retire-tool", 0, "retire the tool registration with this ID")
	if flags.Parse(args) != nil || flags.NArg() != 0 {
		return 2
	}
	if *registerTool || *retireTool != 0 {
		if *registerTool == (*retireTool != 0) || *retireTool < 0 || *printOnly || *bindSymbol != "" || *bindID != 0 || *bindHash != "" {
			fmt.Fprintln(diagnostic, "invalid tool registry mode")
			return 2
		}
		return runRegistry(*registerTool, *retireTool, input, output, diagnostic)
	}
	var bindings []process.ExistingMember
	if *bindSymbol != "" || *bindID != 0 || *bindHash != "" {
		decoded, hashError := hex.DecodeString(*bindHash)
		if *printOnly || !process.ValidSymbol(*bindSymbol) || *bindID <= 0 || hashError != nil || len(decoded) != 32 || len(*bindHash) != 64 {
			fmt.Fprintln(diagnostic, "invalid existing member binding")
			return 2
		}
		bindings = []process.ExistingMember{{Symbol: *bindSymbol, ID: *bindID, SHA256: *bindHash}}
	}
	var blueprint process.Blueprint
	d := json.NewDecoder(io.LimitReader(input, process.MaxDefinitionBytes+1))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(&blueprint) != nil || d.Decode(new(any)) != io.EOF {
		fmt.Fprintln(diagnostic, "invalid blueprint JSON")
		return 2
	}
	if *printOnly {
		if json.NewEncoder(output).Encode(blueprint) != nil {
			return 1
		}
		return 0
	}
	cfg, err := boot.LoadGraph()
	if err != nil {
		fmt.Fprintln(diagnostic, "Graph configuration unavailable")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	publication, err := process.Import(ctx, divoid.NewClient(cfg.URL, cfg.Key, nil, nil), blueprint, bindings...)
	if err != nil {
		_ = json.NewEncoder(output).Encode(publication)
		fmt.Fprintln(diagnostic, "publication incomplete; retain returned allocated IDs for owner cleanup")
		return 1
	}
	if json.NewEncoder(output).Encode(publication) != nil {
		return 1
	}
	return 0
}

func runRegistry(register bool, retire int64, input io.Reader, output, diagnostic io.Writer) int {
	var registration process.ToolRegistration
	if register {
		var err error
		if registration, err = process.DecodeToolRegistration(input); err != nil {
			fmt.Fprintln(diagnostic, "invalid tool registration")
			return 2
		}
	}
	cfg, err := boot.LoadGraph()
	if err != nil {
		fmt.Fprintln(diagnostic, "Graph configuration unavailable")
		return 1
	}
	profile, _, enabled, err := boot.LoadOperator()
	if err != nil || !enabled {
		fmt.Fprintln(diagnostic, "operator profile unavailable")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	store := divoid.NewClient(cfg.URL, cfg.Key, nil, nil)
	var receipt process.ToolReceipt
	if register {
		receipt, err = process.RegisterTool(ctx, store, profile, registration)
	} else {
		receipt, err = process.RetireTool(ctx, store, profile, retire)
	}
	if encodeErr := json.NewEncoder(output).Encode(receipt); err != nil || encodeErr != nil {
		fmt.Fprintln(diagnostic, "tool registry change incomplete; retain returned IDs for owner cleanup")
		return 1
	}
	return 0
}
