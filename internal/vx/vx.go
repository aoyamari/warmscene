// Package vx runs virtax's own command line tool, the only way Warmscene ever asks the cluster for something.
package vx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Run runs one vx command and reads its JSON answer into out, which may be nil. The cluster answers "conflict" when
// something else changed at the same moment; that is asked again for a while.
func Run(ctx context.Context, out any, args ...string) error {
	at := len(args)
	if i := slices.Index(args, "--"); i >= 0 {
		at = i
	}
	args = slices.Insert(slices.Clone(args), at, "--json")
	for try := 0; ; try++ {
		var said, failed bytes.Buffer
		cmd := exec.CommandContext(ctx, "vx", args...)
		cmd.Stdout, cmd.Stderr = &said, &failed
		err := cmd.Run()
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("vx is not on this machine: %w", err)
		}
		// Some versions print a failure on one stream and some on the other, and may still end well.
		var failure struct {
			Failure any    `json:"failure"`
			Message string `json:"message"`
			Reason  string `json:"reason"`
		}
		for _, b := range [][]byte{said.Bytes(), failed.Bytes()} {
			if json.Unmarshal(b, &failure) == nil && failure.Failure != nil {
				break
			}
		}
		if failure.Failure == "conflict" && try < 100 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		if failure.Failure != nil || err != nil {
			why := failure.Message + failure.Reason // a version of vx has the one or the other
			if why == "" {
				why = strings.TrimSpace(failed.String() + " " + said.String())
			}
			if why == "" && err != nil {
				why = err.Error() // it was cut short, and said nothing
			}
			return fmt.Errorf("vx %s: %s", strings.Join(args[:min(2, len(args))], " "), why)
		}
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(said.Bytes(), out); err != nil {
			return fmt.Errorf("vx %s: its answer is not JSON: %w", strings.Join(args[:min(2, len(args))], " "), err)
		}
		return nil
	}
}

// Device is a disk or a net of a machine.
type Device struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Disk    string `json:"disk"`
	MountAt string `json:"mountAt"`
	Network string `json:"network"`
	Address string `json:"address"`
	Egress  any    `json:"egress"`
}

// Shape is what a machine is made of.
type Shape struct {
	Kind    string   `json:"kind"`
	CPUs    int      `json:"cpus"`
	Memory  uint64   `json:"memory"`
	Devices []Device `json:"devices"`
}

// Machine is a machine as the cluster describes it.
type Machine struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Phase string `json:"phase"`
	Shape Shape  `json:"shape"`
}

// Point is a point as the cluster describes it.
type Point struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Of    string `json:"of"` // the machine it was captured of
	Made  string `json:"made"`
	Ready bool   `json:"ready"`
	Shape Shape  `json:"shape"`
	Disks []struct {
		Name string `json:"name"`
		Disk string `json:"disk"`
	} `json:"disks"`
}
