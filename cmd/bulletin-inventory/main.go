// Command bulletin-inventory reads one private inventory as JSON on stdin.
// It has no client, database, filesystem or apply mode.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins/inventory"
)

func run(in io.Reader, out io.Writer) error {
	var request struct {
		Evidence []inventory.Evidence
		Sources  []inventory.Source
		Editions []inventory.Edition
	}
	limited := &io.LimitedReader{R: in, N: 32 << 20}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.Sources == nil || request.Editions == nil || decoder.Decode(new(any)) != io.EOF || limited.N == 0 {
		return errors.New("invalid preview input")
	}
	rows, err := inventory.Plan(request.Sources, request.Editions)
	if err != nil {
		return err
	}
	if request.Evidence != nil {
		steps, err := inventory.Rehearse(rows, request.Evidence)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(steps)
	}
	return json.NewEncoder(out).Encode(rows)
}
func main() {
	if len(os.Args) != 1 || run(os.Stdin, os.Stdout) != nil {
		fmt.Fprintln(os.Stderr, "bulletin inventory preview failed")
		os.Exit(1)
	}
}
