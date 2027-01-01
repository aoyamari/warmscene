// Command check says whether the incident can be rehearsed here. rehearse.py runs it before it makes anything: it makes
// a network, disks and a machine first, and "warmscene seal" can only check all of this once there is a machine.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/support"
)

func main() {
	if err := check(context.Background(), scene.ThisWorker); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// check asks what "warmscene seal" asks before it captures a point, in the same order and by the same means.
func check(ctx context.Context, worker scene.Worker) error {
	pool, err := os.Open(worker.Pool)
	if err != nil {
		return fmt.Errorf("the worker's pool cannot be read here: run this as root on the worker: %w", err)
	}
	pool.Close()
	if err := support.Both(ctx, worker.Installed); err != nil {
		return err
	}
	return chain.Try(ctx, worker.Record)
}
