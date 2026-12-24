package app

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/amichne/attributed/internal/provenance"
)

// jsonOutput binds a command to the one type that it prints with --json, so
// no command can print another shape. The TypeScript reader's types are
// generated from the same declarations; see contracts_test.go.
type jsonOutput[T any] struct {
	command string
}

var (
	blameOutput   = jsonOutput[provenance.BlameResult]{command: "blame"}
	ledgerOutput  = jsonOutput[inventoryOutput]{command: "ledger"}
	recoverOutput = jsonOutput[recoverCommandResult]{command: "recover"}
	statusOutput  = jsonOutput[provenance.StatusResult]{command: "status"}
	verifyOutput  = jsonOutput[verifyResult]{command: "verify"}
)

func (jsonOutput[T]) write(env *Env, value T) error {
	encoder := json.NewEncoder(env.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("encode JSON: %w", err)
	}
	return nil
}

func (output jsonOutput[T]) name() string { return output.command }

func (jsonOutput[T]) document() reflect.Type { return reflect.TypeFor[T]() }
