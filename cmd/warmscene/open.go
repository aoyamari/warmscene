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
	"strings"
	"time"

	"github.com/aoyamari/warmscene/internal/support"
	"github.com/aoyamari/warmscene/internal/vx"
)

func open(ctx context.Context, args []string) error {
	set := flags("open", "[--in FOLDER] [--keep] POINT [-- COMMAND [ARGUMENT...]]", `
Runs the machine again from a point: same processes, same memory, same open files, from the moment of the capture on. It
is a copy with disks of its own, in a new network with nothing else in it, and none of its nets lets anything out. The
machine the point was captured of is not touched.

COMMAND runs inside the copy, or a shell if none is given. When it ends, the copy and all that was made for it are
removed. If the cluster did not say what it made, nothing is guessed: what may be left behind is printed.`)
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
	if *folder != "" {
		if _, err := from(*folder, &id); err != nil {
			return err
		}
	}
	if err := support.Cluster(ctx); err != nil {
		return fmt.Errorf("%w\nNothing was made", err)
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

// made is what was made in the cluster for one copy, in the order it was made. It has only what the cluster itself gave
// the ID of in its answer to making it, and only that is ever removed.
type made struct{ things [][2]string }

func (x *made) add(kind, id string) { x.things = append(x.things, [2]string{kind, id}) }

// removing gives the commands that remove a thing by hand.
func removing(kind, id string) string {
	var out string
	if kind == "machine" {
		out = "  vx machine stop " + id + " --force --wait\n"
	}
	return out + "  vx " + kind + " remove " + id + "\n"
}

func (x *made) how() string {
	var out string
	for _, t := range slices.Backward(x.things) {
		out += removing(t[0], t[1])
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
			errs = append(errs, fmt.Errorf("%s %s is left behind: %w. To remove it:\n%s", t[0], t[1], err, removing(t[0], t[1])))
		}
		x.things = x.things[:len(x.things)-1]
	}
	return errors.Join(errs...)
}

// lost says what may be left behind when making something ended without an ID: the cluster can do its part and the answer
// not arrive. It removes nothing. Any number of things may have the same name, and what was asked for may appear in the
// list only later, so nothing it finds there, or doesn't, shows whose it is.
func lost(kind, name string, why error) error {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	var all map[string]json.RawMessage
	var things []struct{ ID, Name string }
	err := vx.Run(ctx, &all, kind, "list")
	if err == nil {
		err = json.Unmarshal(all[kind+"s"], &things)
	}
	var found string
	for _, t := range things {
		if t.Name == name {
			found += removing(kind, t.ID)
		}
	}
	var now string
	switch {
	case err != nil:
		now = fmt.Sprintf("The list of the cluster could not be read: %v. Look for it there later: vx %s list", err, kind)
	case found == "":
		now = fmt.Sprintf("The cluster lists none with that name now, and it may appear later: vx %s list", kind)
	default:
		now = "The cluster lists this, and it is not removed, because a name does not show who made it. If nobody else did:\n" + strings.TrimSuffix(found, "\n")
	}
	return errors.Join(why, fmt.Errorf("a %s named %s may be left behind. %s", kind, name, now))
}

// make makes one thing and notes its ID.
func (x *made) make(ctx context.Context, kind, name string, args ...string) (string, error) {
	var answer struct {
		ID string `json:"id"`
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	err := vx.Run(ctx, &answer, append(args, "--name", name)...)
	if err == nil && answer.ID == "" {
		err = fmt.Errorf("vx %s: its answer has no ID", strings.Join(args[:2], " "))
	}
	if errors.Is(err, context.Canceled) { // stopped before it was asked, or while the cluster only said "not now"
		return "", err
	}
	if err != nil {
		return "", lost(kind, name, err)
	}
	x.add(kind, answer.ID)
	return answer.ID, nil
}

// mostStart is how long the copy may take to run.
const mostStart = 2 * time.Minute

// copy makes a machine that carries on from a point. It gives the machine only after the cluster has confirmed that
// every net of it is in the new network and lets nothing out.
func (x *made) copy(ctx context.Context, p *vx.Point) (*vx.Machine, error) {
	b := make([]byte, 4)
	rand.Read(b)
	name := "warmscene-open-" + hex.EncodeToString(b)

	network, err := x.make(ctx, "network", name, "network", "create")
	if err != nil {
		return nil, err
	}
	disks := map[string]string{}
	for _, d := range p.Disks {
		disk, err := x.make(ctx, "disk", name+"-"+d.Name, "disk", "copy", d.Disk)
		if err != nil {
			return nil, err
		}
		if err := vx.Run(ctx, nil, "disk", "wait", disk); err != nil {
			return nil, err
		}
		disks[d.Name] = disk
	}
	if disks["boot"] == "" {
		return nil, errors.New("the point has no boot disk")
	}

	args := []string{"machine", "create", disks["boot"], "--point", p.ID}
	for _, d := range p.Shape.Devices {
		switch {
		case d.Kind == "net":
			args = append(args, "--net", d.Name+"="+network, "--egress", d.Name+"=none")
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
	// Not with --wait: vx would give the ID only after the machine runs, and not at all if that is cut short.
	id, err := x.make(ctx, "machine", name, args...)
	if err != nil {
		return nil, err
	}
	start, stop := context.WithTimeout(ctx, mostStart)
	defer stop()
	if err := vx.Run(start, nil, "machine", "wait", id, "running"); err != nil {
		if ctx.Err() == nil && start.Err() != nil {
			err = fmt.Errorf("the copy did not run within %v", mostStart)
		}
		return nil, err
	}
	var m vx.Machine
	if err := vx.Run(ctx, &m, "machine", "get", id); err != nil {
		return nil, err
	}
	for _, d := range m.Shape.Devices {
		if d.Kind == "net" && (d.Network != network || d.Egress != false) {
			return nil, fmt.Errorf("the cluster does not say that %s of the copy is closed off, so it is not opened", d.Name)
		}
	}
	return &m, nil
}
