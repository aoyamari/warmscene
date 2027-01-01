package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/scene"
	"github.com/aoyamari/warmscene/internal/support"
	"github.com/aoyamari/warmscene/internal/supporttest"
)

// asWorker makes this computer look like a worker with a pool, an empty record, and this release of virtax installed.
func asWorker(t *testing.T, release, kernel string) {
	t.Helper()
	before, dir := scene.ThisWorker, t.TempDir()
	t.Cleanup(func() { scene.ThisWorker = before })
	scene.ThisWorker.Pool, scene.ThisWorker.Record = filepath.Join(dir, "pool.img"), filepath.Join(dir, "worker")
	scene.ThisWorker.Installed = supporttest.Installed(t, release, kernel)
	for _, name := range []string{"log", "state.rows"} {
		if err := os.MkdirAll(filepath.Join(scene.ThisWorker.Record, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(scene.ThisWorker.Pool, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

var onlyVersions = []string{"version --json", "cluster version --json"}

// On a cluster that Warmscene cannot read, nothing but versions is asked: no machine is looked at, no point captured,
// nothing made.
func TestNothingIsTouchedUnlessSupported(t *testing.T) {
	for name, x := range map[string]struct{ release, kernel, vx, cluster, reason string }{
		"rules 16":          {"0.1.24", supporttest.Kernel24, supporttest.GoodVX, supporttest.Rules16, "by rules 16, and Warmscene can read rules 5 to 12"},
		"0.1.29 everywhere": {"0.1.29", supporttest.Kernel29, `{"release":"0.1.29"}`, supporttest.Rules16, "by rules 16"},
		"another vx":        {"0.1.24", supporttest.Kernel24, `{"release":"0.1.29"}`, supporttest.GoodCluster, `the vx here is "0.1.29"`},
	} {
		t.Run(name, func(t *testing.T) {
			asWorker(t, x.release, x.kernel)
			folder := filepath.Join(t.TempDir(), "evidence")
			for _, c := range []struct {
				run  func() error
				says string
			}{
				{func() error { return seal(context.Background(), []string{"mch_one", folder}) }, "No point was captured"},
				{func() error {
					return seal(context.Background(), []string{"--points", "0", "--with", "pnt_one", "mch_one", folder})
				}, "No point was captured"},
				{func() error { return open(context.Background(), []string{"pnt_one", "--", "true"}) }, "Nothing was made"},
			} {
				asked := supporttest.VX(t, x.vx, x.cluster)
				err := c.run()
				if !errors.Is(err, support.Err) || !strings.Contains(err.Error(), x.reason) || !strings.HasSuffix(err.Error(), c.says) {
					t.Errorf("not the error there should be: %v", err)
				}
				if got := asked(); !slices.Equal(got, onlyVersions) {
					t.Errorf("vx was asked %q", got)
				}
			}
			if _, err := os.Lstat(folder); !os.IsNotExist(err) {
				t.Errorf("there is a folder: %v", err)
			}
		})
	}
}

// The other way around: with the release it is made for, the same commands go on to capture a point and to make a copy.
func TestSupportedGoesOn(t *testing.T) {
	asWorker(t, "0.1.24", supporttest.Kernel24)
	asked := supporttest.VX(t, supporttest.GoodVX, supporttest.GoodCluster)
	err := seal(context.Background(), []string{"mch_one", filepath.Join(t.TempDir(), "evidence")})
	if got := asked(); err == nil || errors.Is(err, support.Err) || len(got) != 4 || !strings.HasPrefix(got[3], "machine capture mch_one ") {
		t.Errorf("no point was asked for: %q, %v", got, err)
	}
	asked = supporttest.VX(t, supporttest.GoodVX, supporttest.GoodCluster)
	err = open(context.Background(), []string{"pnt_one", "--", "true"})
	if got := asked(); err == nil || errors.Is(err, support.Err) || len(got) < 4 || !strings.HasPrefix(got[3], "network create ") {
		t.Errorf("no copy was begun: %q, %v", got, err)
	}
}

func TestSealRefusesAKernelOfTheMachinesOwn(t *testing.T) {
	asWorker(t, "0.1.24", supporttest.Kernel24)
	t.Setenv("KIND", "efi")
	asked := supporttest.VX(t, supporttest.GoodVX, supporttest.GoodCluster)
	err := seal(context.Background(), []string{"mch_one", filepath.Join(t.TempDir(), "evidence")})
	if got := asked(); !errors.Is(err, support.Err) || len(got) != 3 || got[2] != "machine get mch_one --json" {
		t.Errorf("vx was asked %q: %v", got, err)
	}
}

// What the chain reader cannot read before the first point, it cannot read after it either.
func TestSealReadsTheRecordFirst(t *testing.T) {
	asWorker(t, "0.1.24", supporttest.Kernel24)
	store := filepath.Join(scene.ThisWorker.Record, "state.rows")
	if err := errors.Join(os.Remove(store), os.WriteFile(store, []byte("not a store"), 0o600)); err != nil {
		t.Fatal(err)
	}
	asked := supporttest.VX(t, supporttest.GoodVX, supporttest.GoodCluster)
	err := seal(context.Background(), []string{"mch_one", filepath.Join(t.TempDir(), "evidence")})
	if err == nil || !strings.Contains(err.Error(), "the cluster's record does not give") || !strings.HasSuffix(err.Error(), "No point was captured") {
		t.Errorf("not the error there should be: %v", err)
	}
	if got := asked(); len(got) != 3 {
		t.Errorf("vx was asked %q", got)
	}
}

// diff and maps read the worker's own files and ask no cluster, so they go by what is installed.
func TestReadingTheWorkerUnlessSupported(t *testing.T) {
	for _, run := range []func() error{
		func() error { return diff([]string{"pnt_one", "pnt_two"}) },
		func() error { return listMaps([]string{"pnt_one"}) },
	} {
		asWorker(t, "0.1.29", supporttest.Kernel29)
		if err := run(); !errors.Is(err, support.Err) || !strings.Contains(err.Error(), `this worker has virtax "0.1.29"`) {
			t.Errorf("not the error there should be: %v", err)
		}
		asWorker(t, "0.1.24", supporttest.Kernel24)
		if err := run(); err == nil || !strings.Contains(err.Error(), "the record has no point pnt_one") {
			t.Errorf("the record was not asked: %v", err)
		}
	}
}
