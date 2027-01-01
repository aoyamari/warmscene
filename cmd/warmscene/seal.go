package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aoyamari/warmscene/internal/chain"
	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/support"
	"github.com/aoyamari/warmscene/internal/vx"
)

func seal(ctx context.Context, args []string) error {
	set := flags("seal", "[--points N] [--every TIME] [--with POINT,...] [--why TEXT] MACHINE FOLDER", `
Captures points of a running machine one after the other, copies all they are made of into a new folder, notes what
changed from each to the next, and prints the seal: one hash that covers it all. The machine keeps running. The points
stay in the cluster, so that "warmscene open" can run them. MACHINE is an ID, as "vx machine list" shows it.

The folder holds all of the machine's memory, and with it every secret that was in there.`)
	count := set.Int("points", 2, "how many points to capture")
	every := set.Duration("every", 30*time.Second, "`time` between a point that is ready and the next capture")
	with := set.String("with", "", "older `points` of the same machine to seal too, with commas between them")
	why := set.String("why", "", "a `note` for whoever reads the evidence")
	parse(set, args, 2)
	folder := set.Arg(1)
	begin := time.Now()
	say := func(format string, a ...any) {
		fmt.Fprintf(stderr, "%6.1fs  %s\n", time.Since(begin).Seconds(), fmt.Sprintf(format, a...))
	}

	// What would stop the sealing is better known before the machine is touched.
	if _, err := os.Lstat(folder); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is there already", folder)
	}
	f, err := os.Open(scene.ThisWorker.Pool)
	if err != nil {
		return fmt.Errorf("the worker's pool cannot be read here: run this as root on the machine's worker: %w", err)
	}
	f.Close()
	none := func(err error) error { return fmt.Errorf("%w\nNo point was captured", err) }
	if err := support.Both(ctx, scene.ThisWorker.Installed); err != nil {
		return none(err)
	}
	var m vx.Machine
	if err := vx.Run(ctx, &m, "machine", "get", set.Arg(0)); err != nil {
		return err
	}
	if err := support.Machine(&m); err != nil {
		return none(err)
	}
	points := map[string]evidence.About{}
	add := func(p vx.Point) error {
		if p.Of != m.ID {
			return fmt.Errorf("point %s is not of machine %s", p.ID, m.ID)
		}
		points[p.ID] = evidence.About{Name: p.Name, Captured: p.Made}
		return nil
	}
	for _, id := range strings.FieldsFunc(*with, func(r rune) bool { return r == ',' }) {
		var p vx.Point
		if err := vx.Run(ctx, &p, "point", "get", id); err != nil {
			return err
		}
		if err := add(p); err != nil {
			return err
		}
	}
	if len(points)+max(*count, 0) == 0 {
		return errors.New("there is nothing to seal: ask for points, or name some")
	}
	if err := chain.Try(ctx, scene.ThisWorker.Record); err != nil {
		return none(err)
	}

	// From here on, a failure must not lose what was captured.
	keep := func(err error) error {
		var ids []string
		for id := range points {
			ids = append(ids, id)
		}
		if err == nil || len(ids) == 0 {
			return err
		}
		return fmt.Errorf("%w\nThe points are still in the cluster. To seal them without capturing more: warmscene seal --points 0 --with %s %s %s", err, strings.Join(ids, ","), m.ID, folder)
	}
	stamp, next := begin.UTC().Format("20060102T150405Z"), time.Now()
	for i := range *count {
		select {
		case <-ctx.Done():
			return keep(errors.New("stopped"))
		case <-time.After(time.Until(next)):
		}
		var p vx.Point
		if err := vx.Run(ctx, &p, "machine", "capture", m.ID, "--name", fmt.Sprintf("warmscene-%s-%d", stamp, i)); err != nil {
			return keep(err)
		}
		points[p.ID] = evidence.About{Name: p.Name}
		if err := vx.Run(ctx, nil, "point", "wait", p.ID); err != nil {
			return keep(err)
		}
		if err := vx.Run(ctx, &p, "point", "get", p.ID); err != nil {
			return keep(err)
		}
		if err := add(p); err != nil {
			return keep(err)
		}
		say("captured %s", p.ID)
		next = time.Now().Add(*every) // from here and not from the capture, so that a slow disk does not mean one capture after the other
	}
	d, err := evidence.Seal(scene.ThisWorker, evidence.Order{Virtax: support.Release, Machine: strings.TrimSpace(m.ID + " " + m.Name), Why: *why, Points: points, Folder: folder, Say: say, Context: ctx})
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("stopped")
		}
		return keep(err)
	}
	defer d.Close()
	say("sealed %d points in %s", len(d.Manifest.Points), folder)
	for _, p := range d.Manifest.Points {
		fmt.Fprintf(stdout, "%s  %s  %s\n", p.Label, p.ID, p.Captured)
	}
	fmt.Fprintf(stdout, "seal %s\n", d.Seal)
	return nil
}
