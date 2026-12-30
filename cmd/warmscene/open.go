package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/aoyamari/warmscene/internal/vx"
)

func open(ctx context.Context, args []string) error {
	set := flags("open", "[--in FOLDER] [--keep] POINT [-- COMMAND [ARGUMENT...]]", `
Runs the machine again from a point: same processes, same memory, same open files, from the moment of the capture on. It
is a copy with disks of its own, in a new network with nothing else in it, and none of its nets lets anything out. The
machine the point was captured of is not touched.

COMMAND runs inside the copy, or a shell if none is given. When it ends, the copy and all that was made for it are
removed.`)
	folder := set.String("in", "", "the point is one of the sealed evidence in this `folder`; it has to be in the cluster still")
	keep := set.Bool("keep", false, "leave the copy running, and say how to remove it")
	set.Parse(args)
	command := set.Args()
	if len(command) == 0 {
		set.Usage()
		os.Exit(2)
	}
	id := command[0]
	if command = command[1:]; len(command) > 0 && command[0] == "--" {
		command = command[1:]
	}
	if _, err := from(*folder, &id); err != nil {
		return err
	}

	var p vx.Point
	if err := vx.Run(ctx, &p, "point", "get", id); err != nil {
		return err
	}
	if !p.Ready {
		return fmt.Errorf("point %s is not ready", id)
	}
	begin := time.Now()
	made := &made{}
	m, err := made.copy(ctx, &p)
	if err == nil && *keep {
		fmt.Fprintf(stdout, "%s\n", m.ID)
		fmt.Fprintf(stderr, "Running again after %.1fs, alone and with no way out. To look inside: vx machine exec %s -- sh\nTo remove it:\n%s", time.Since(begin).Seconds(), m.ID, made.how())
		return nil
	}
	if err == nil {
		fmt.Fprintf(stderr, "Running again after %.1fs as machine %s, alone and with no way out.\n", time.Since(begin).Seconds(), m.ID)
		err = inside(ctx, m.ID, command)
	}
	// Removed even if the wait was cut short, so with a context of its own.
	after, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	left := made.remove(after)
	if left != nil {
		fmt.Fprintln(stderr, "warmscene:", left) // said here, because the command may end with a code of its own
	}
	return errors.Join(err, left)
}

// inside runs a command in a machine with this program's own input and output.
func inside(ctx context.Context, id string, command []string) error {
	args := []string{"machine", "exec"}
	if len(command) == 0 {
		command = []string{"sh"}
	} else {
		args = append(args, "--no-terminal")
	}
	cmd := exec.CommandContext(ctx, "vx", append(append(args, id, "--"), command...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// made is what was made in the cluster for one copy, in the order it was made.
type made struct{ things [][2]string }

func (x *made) add(kind, id string) { x.things = append(x.things, [2]string{kind, id}) }

func (x *made) how() string {
	var out string
	for _, t := range slices.Backward(x.things) {
		if t[0] == "machine" {
			out += "  vx machine stop " + t[1] + " --force --wait\n"
		}
		out += "  vx " + t[0] + " remove " + t[1] + "\n"
	}
	return out
}

func (x *made) remove(ctx context.Context) error {
	var errs []error
	for len(x.things) > 0 {
		t := x.things[len(x.things)-1]
		if t[0] == "machine" {
			_ = vx.Run(ctx, nil, "machine", "stop", t[1], "--force", "--wait") // it may have stopped by itself
		}
		if err := vx.Run(ctx, nil, t[0], "remove", t[1]); err != nil {
			errs = append(errs, fmt.Errorf("%s %s is left behind: %w", t[0], t[1], err))
		}
		x.things = x.things[:len(x.things)-1]
	}
	return errors.Join(errs...)
}

// lost looks for something that is there although making it failed: the cluster can do its part and the answer not arrive.
// What it finds is removed with the rest. It gives back why the making failed.
func (x *made) lost(kind, name string, why error) error {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	var all map[string]json.RawMessage
	var things []struct{ ID, Name string }
	err := vx.Run(ctx, &all, kind, "list")
	if err == nil {
		err = json.Unmarshal(all[kind+"s"], &things)
	}
	if err != nil {
		return errors.Join(why, fmt.Errorf("a %s named %s may be left behind: %w", kind, name, err))
	}
	for _, t := range things {
		if t.Name == name {
			x.add(kind, t.ID)
		}
	}
	return why
}

// copy makes a machine that carries on from a point. It gives the machine only after the cluster has confirmed that
// every net of it is in the new network and lets nothing out.
func (x *made) copy(ctx context.Context, p *vx.Point) (*vx.Machine, error) {
	b := make([]byte, 4)
	rand.Read(b)
	name := "warmscene-open-" + hex.EncodeToString(b)

	var network struct {
		ID string `json:"id"`
	}
	if err := vx.Run(ctx, &network, "network", "create", "--name", name); err != nil {
		return nil, x.lost("network", name, err)
	}
	x.add("network", network.ID)

	disks := map[string]string{}
	for _, d := range p.Disks {
		var disk struct {
			ID string `json:"id"`
		}
		if err := vx.Run(ctx, &disk, "disk", "copy", d.Disk, "--name", name+"-"+d.Name); err != nil {
			return nil, x.lost("disk", name+"-"+d.Name, err)
		}
		x.add("disk", disk.ID)
		if err := vx.Run(ctx, nil, "disk", "wait", disk.ID); err != nil {
			return nil, err
		}
		disks[d.Name] = disk.ID
	}
	if disks["boot"] == "" {
		return nil, errors.New("the point has no boot disk")
	}

	args := []string{"machine", "create", disks["boot"], "--name", name, "--point", p.ID, "--wait"}
	for _, d := range p.Shape.Devices {
		switch {
		case d.Kind == "net":
			args = append(args, "--net", d.Name+"="+network.ID, "--egress", d.Name+"=none")
		case d.Kind == "block" && d.Name != "boot":
			if disks[d.Name] == "" {
				return nil, fmt.Errorf("the point has no disk %s", d.Name)
			}
			block := d.Name + "=" + disks[d.Name]
			if d.MountAt != "" {
				block += ":" + d.MountAt
			}
			args = append(args, "--block", block)
		}
	}
	var m vx.Machine
	if err := vx.Run(ctx, &m, args...); err != nil {
		return nil, x.lost("machine", name, err)
	}
	x.add("machine", m.ID)
	if err := vx.Run(ctx, &m, "machine", "get", m.ID); err != nil {
		return nil, err
	}
	for _, d := range m.Shape.Devices {
		if d.Kind == "net" && (d.Network != network.ID || d.Egress != false) {
			return nil, fmt.Errorf("the cluster does not say that %s of the copy is closed off, so it is not opened", d.Name)
		}
	}
	return &m, nil
}
