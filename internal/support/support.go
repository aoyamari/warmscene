// Package support says, before a machine is touched, whether the virtax at hand is the one Warmscene can read. It only
// ever asks for versions.
package support

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aoyamari/warmscene/internal/vx"
)

// Release is the one release of virtax that Warmscene was made for.
const Release = "0.1.24"

const (
	// build is what every node of that release calls the part of it that keeps the cluster's record.
	build = "725b80e7220e75ca"
	// The record is kept by numbered rules. That release, and so the chain reader built from it, can apply these: APPLIES in
	// virtax's cluster/src/lib.rs.
	firstRules, lastRules = 5, 12
	// kernel is the SHA-256 of the guest kernel it ships, the one that internal/guest/kernels describes.
	kernel = "083012a21897a720f8431fe8e37fca999cd57e200e3073668d339a76a21eae30"
)

// Err is for anything but that release.
var Err = errors.New("Warmscene supports virtax " + Release + " only; see README: Install virtax " + Release)

func unsupported(why []string) error {
	if len(why) == 0 {
		return nil
	}
	return fmt.Errorf("%w\n  %s", Err, strings.Join(why, "\n  "))
}

// Worker checks what virtax's installer noted on this worker. Installed is the folder it notes it in.
func Worker(installed string) error {
	why, err := worker(installed)
	if err != nil {
		return err
	}
	return unsupported(why)
}

// Cluster checks the vx on the PATH and the nodes of the cluster it talks to.
func Cluster(ctx context.Context) error {
	why, err := cluster(ctx)
	if len(why) == 0 {
		return err
	}
	return unsupported(why) // a version that is not supported may be why the rest could not be asked
}

// Both checks the worker and the cluster, and tells all that is wrong at once.
func Both(ctx context.Context, installed string) error {
	here, err := worker(installed)
	if err != nil {
		return err
	}
	there, err := cluster(ctx)
	if why := append(here, there...); len(why) > 0 {
		return unsupported(why)
	}
	return err
}

// Evidence checks the release that sealed evidence says its points are of. Evidence from before 2027 does not say.
func Evidence(release string) error {
	if release == "" || release == Release {
		return nil
	}
	return unsupported([]string{fmt.Sprintf("this evidence is of virtax %q", release)})
}

// Machine checks the kind of a machine, as the cluster calls it.
func Machine(m *vx.Machine) error {
	if m.Shape.Kind == "efi" {
		return unsupported([]string{fmt.Sprintf("machine %s boots a kernel of its own, and not the one virtax %s ships", m.ID, Release)})
	}
	return nil
}

func worker(installed string) (why []string, err error) {
	read := func(name string) []string {
		b, failed := os.ReadFile(filepath.Join(installed, name))
		if failed != nil && err == nil {
			err = fmt.Errorf("cannot tell which virtax is installed here: %w. Run this as root on the machine's worker", failed)
		}
		return strings.Split(string(b), "\n")
	}
	// The first line is the release. Each line after it is the SHA-256 and the path of a file that was installed.
	programs, guest := read("installed-server-version-worker"), read("installed-guest-version")
	if err != nil {
		return nil, err
	}
	if release := strings.TrimSpace(programs[0]); release != Release {
		why = append(why, fmt.Sprintf("this worker has virtax %q", release))
	}
	for _, line := range guest[1:] {
		if hash, path, _ := strings.Cut(line, " "); hash == kernel && strings.HasSuffix(path, "/bzImage") {
			return why, nil
		}
	}
	return append(why, fmt.Sprintf("the guest kernel of virtax %q is not the one Warmscene knows", strings.TrimSpace(guest[0]))), nil
}

func cluster(ctx context.Context) (why []string, err error) {
	var mine struct{ Release string }
	if err := vx.Run(ctx, &mine, "version"); err != nil {
		return nil, err
	}
	if mine.Release != Release {
		why = append(why, fmt.Sprintf("the vx here is %q", mine.Release))
	}
	var all struct {
		Build     string
		Differing []string // nodes that run another build than the one that answers
		Rules     int
	}
	if err := vx.Run(ctx, &all, "cluster", "version"); err != nil {
		return why, err
	}
	if all.Rules < firstRules || all.Rules > lastRules {
		why = append(why, fmt.Sprintf("the cluster keeps its record by rules %d, and Warmscene can read rules %d to %d", all.Rules, firstRules, lastRules))
	}
	if all.Build != build {
		why = append(why, fmt.Sprintf("the cluster runs build %q, and virtax %s is build %q", all.Build, Release, build))
	}
	if len(all.Differing) > 0 {
		why = append(why, fmt.Sprintf("nodes of the cluster run another build: %s", strings.Join(all.Differing, ", ")))
	}
	return why, nil
}
