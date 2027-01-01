package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/supporttest"
)

// The test program is also the program it tests, for a worker whose files are in the folder that CHECK_AT names.
func TestMain(m *testing.M) {
	if at := os.Getenv("CHECK_AT"); at != "" {
		scene.ThisWorker = worker(at)
		main()
		return
	}
	os.Exit(m.Run())
}

func worker(at string) scene.Worker {
	return scene.Worker{Pool: filepath.Join(at, "pool.img"), Record: filepath.Join(at, "worker"), Installed: at}
}

// rehearse runs the rehearsal itself, rehearse.py as it is, with the check built from here. It gives back what it printed
// as its errors.
func rehearse(t *testing.T, at string) string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("there is no python3 here")
	}
	us, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("rehearse.py")
	if err != nil {
		t.Fatal(err)
	}
	demo := t.TempDir()
	if err := errors.Join(
		os.WriteFile(filepath.Join(demo, "rehearse.py"), script, 0o600),
		os.WriteFile(filepath.Join(demo, "check"), []byte("#!/bin/sh\nCHECK_AT='"+at+"' exec '"+us+"'\n"), 0o700),
	); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(demo, "incident")
	cmd := exec.Command(python, "-B", "-c", "import sys; sys.path.insert(0, sys.argv[1]); import rehearse; rehearse.main(sys.argv[2])", demo, folder)
	var said strings.Builder
	cmd.Stderr = &said
	var ended *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &ended) || ended.ExitCode() != 1 {
		t.Errorf("it did not end with 1: %v", err)
	}
	if _, err := os.Lstat(folder); !os.IsNotExist(err) {
		t.Errorf("there is a folder: %v", err)
	}
	return said.String()
}

const wrongRelease = "Warmscene supports virtax 0.1.24 only; see README: Install virtax 0.1.24\n  "

// With one thing wrong, the rehearsal says which, and vx was asked for versions at most: nothing is made.
func TestNothingIsMade(t *testing.T) {
	const build = `"build":"725b80e7220e75ca"`
	versions := []string{"version --json", "cluster version --json"}
	remove := func(names ...string) func(string) error {
		return func(at string) error { return os.RemoveAll(filepath.Join(append([]string{at}, names...)...)) }
	}
	for name, x := range map[string]struct {
		release, kernel string // installed on the worker; as they should be if they are empty
		vx, cluster     string // what vx says; the same
		spoil           func(at string) error
		says            string
		whole           bool     // it says that and nothing else
		asked           []string // of vx
	}{
		"another vx": {vx: `{"release":"0.1.29"}`, asked: versions, whole: true,
			says: wrongRelease + `the vx here is "0.1.29"`},
		"rules 16, same build": {cluster: `{` + build + `,"differing":[],"rules":16}`, asked: versions, whole: true,
			says: wrongRelease + "the cluster keeps its record by rules 16, and Warmscene can read rules 5 to 12"},
		"rules 4, same build": {cluster: `{` + build + `,"differing":[],"rules":4}`, asked: versions, whole: true,
			says: wrongRelease + "the cluster keeps its record by rules 4, and Warmscene can read rules 5 to 12"},
		"another build, same rules": {cluster: `{"build":"0123456789abcdef","differing":[],"rules":12}`, asked: versions, whole: true,
			says: wrongRelease + `the cluster runs build "0123456789abcdef", and virtax 0.1.24 is build "725b80e7220e75ca"`},
		"half upgraded, same build": {cluster: `{` + build + `,"differing":["worker-0"],"rules":12}`, asked: versions, whole: true,
			says: wrongRelease + "nodes of the cluster run another build: worker-0"},
		"another worker": {release: "0.1.29", asked: versions, whole: true,
			says: wrongRelease + `this worker has virtax "0.1.29"`},
		"another guest kernel": {kernel: supporttest.Kernel29, asked: versions, whole: true,
			says: wrongRelease + `the guest kernel of virtax "0.1.24" is not the one Warmscene knows`},
		"no note of the worker": {spoil: remove("installed-server-version-worker"),
			says: "cannot tell which virtax is installed here: open "},
		"no note of the guest": {spoil: remove("installed-guest-version"),
			says: "cannot tell which virtax is installed here: open "},
		"no pool": {spoil: remove("pool.img"),
			says: "the worker's pool cannot be read here: run this as root on the worker: open "},
		"no record": {spoil: remove("worker"), asked: versions,
			says: "copying the cluster's record: "},
		"a record that is none": {asked: versions, spoil: func(at string) error {
			store := filepath.Join(at, "worker", "state.rows")
			return errors.Join(os.Remove(store), os.WriteFile(store, []byte("not a store"), 0o600))
		}, says: "the cluster's record does not give what was asked: "},
	} {
		t.Run(name, func(t *testing.T) {
			or := func(a, b string) string {
				if a == "" {
					return b
				}
				return a
			}
			at := supporttest.Worker(t, or(x.release, "0.1.24"), or(x.kernel, supporttest.Kernel24))
			if x.spoil != nil {
				if err := x.spoil(at); err != nil {
					t.Fatal(err)
				}
			}
			asked := supporttest.VX(t, or(x.vx, supporttest.GoodVX), or(x.cluster, supporttest.GoodCluster))
			said := rehearse(t, at)
			reason, made := strings.CutSuffix(said, "\nNothing was made.\n")
			if !made || !strings.HasPrefix(reason, x.says) || x.whole && reason != x.says {
				t.Errorf("not the reason there should be: %q", said)
			}
			if got := asked(); !slices.Equal(got, x.asked) {
				t.Errorf("vx was asked %q", got)
			}
		})
	}
}

// With nothing wrong it goes on, and the first thing it makes is the network.
func TestGoesOn(t *testing.T) {
	at := supporttest.Worker(t, "0.1.24", supporttest.Kernel24)
	asked := supporttest.VX(t, supporttest.GoodVX, supporttest.GoodCluster)
	said := rehearse(t, at)
	if want := []string{"version --json", "cluster version --json", "network create --name warmscene-demo --json"}; !slices.Equal(asked(), want) {
		t.Errorf("vx was asked %q: %s", asked(), said)
	}
}

// Without the check there is no rehearsal either.
func TestNoCheck(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("there is no python3 here")
	}
	script, err := os.ReadFile("rehearse.py")
	if err != nil {
		t.Fatal(err)
	}
	demo := t.TempDir()
	if err := os.WriteFile(filepath.Join(demo, "rehearse.py"), script, 0o600); err != nil {
		t.Fatal(err)
	}
	asked := supporttest.VX(t, supporttest.GoodVX, supporttest.GoodCluster)
	out, err := exec.Command(python, "-B", "-c", "import sys; sys.path.insert(0, sys.argv[1]); import rehearse; rehearse.main(sys.argv[1] + '/incident')", demo).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "go build -trimpath -o demo/check ./demo") {
		t.Errorf("it does not say what to build: %s", out)
	}
	if got := asked(); got != nil {
		t.Errorf("vx was asked %q", got)
	}
}
