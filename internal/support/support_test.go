package support

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/supporttest"
	"github.com/aoyamari/warmscene/internal/vx"
)

// holds checks that an error is the one about the release, begins with what to do, and names the reason.
func holds(t *testing.T, err error, reasons ...string) {
	t.Helper()
	if !errors.Is(err, Err) || !strings.HasPrefix(err.Error(), "Warmscene supports virtax 0.1.24 only; see README: Install virtax 0.1.24\n") {
		t.Fatalf("not the error about the release: %v", err)
	}
	if got := strings.Count(err.Error(), "\n"); got != len(reasons) {
		t.Errorf("%d reasons, and not %d: %v", got, len(reasons), err)
	}
	for _, r := range reasons {
		if !strings.Contains(err.Error(), r) {
			t.Errorf("%q is not among the reasons: %v", r, err)
		}
	}
}

func TestCluster(t *testing.T) {
	const build = `"build":"725b80e7220e75ca"`
	for name, x := range map[string]struct {
		vx, cluster string
		reasons     []string // none if it is supported
	}{
		"0.1.24":                 {supporttest.GoodVX, supporttest.GoodCluster, nil},
		"rules 5, not raised":    {supporttest.GoodVX, `{` + build + `,"differing":[],"rules":5}`, nil},
		"rules 16":               {supporttest.GoodVX, supporttest.Rules16, []string{"by rules 16, and Warmscene can read rules 5 to 12", `"5d0c2a9e13f7b846"`}},
		"rules 16 by themselves": {supporttest.GoodVX, `{` + build + `,"differing":[],"rules":16}`, []string{"by rules 16,"}},
		"rules 13":               {supporttest.GoodVX, `{` + build + `,"differing":[],"rules":13}`, []string{"by rules 13,"}},
		"rules 4":                {supporttest.GoodVX, `{` + build + `,"differing":[],"rules":4}`, []string{"by rules 4,"}},
		"no rules said":          {supporttest.GoodVX, `{` + build + `}`, []string{"by rules 0,"}},
		"0.1.23, rules 12 too":   {supporttest.GoodVX, `{"build":"0123456789abcdef","differing":[],"rules":12}`, []string{`"0123456789abcdef"`}},
		"half upgraded":          {supporttest.GoodVX, `{` + build + `,"differing":["worker-0","ingress-0"],"rules":12}`, []string{"another build: worker-0, ingress-0"}},
		"a newer vx":             {`{"release":"0.1.29"}`, supporttest.GoodCluster, []string{`the vx here is "0.1.29"`}},
		"all of it newer":        {`{"release":"0.1.29"}`, supporttest.Rules16, []string{`"0.1.29"`, "rules 16", `"5d0c2a9e13f7b846"`}},
		"a newer vx, no cluster": {`{"release":"0.1.29"}`, `{"failure":"unreachable","reason":"no answer"}`, []string{`"0.1.29"`}},
	} {
		t.Run(name, func(t *testing.T) {
			asked := supporttest.VX(t, x.vx, x.cluster)
			err := Cluster(context.Background())
			if x.reasons == nil && err != nil {
				t.Fatal(err)
			}
			if x.reasons != nil {
				holds(t, err, x.reasons...)
			}
			if got := strings.Join(asked(), ","); got != "version --json,cluster version --json" {
				t.Errorf("vx was asked %s", got)
			}
		})
	}
}

// A cluster that does not answer is not a cluster of another release, and not one of this release either.
func TestNoAnswer(t *testing.T) {
	supporttest.VX(t, supporttest.GoodVX, `{"failure":"unreachable","reason":"no answer"}`)
	for _, err := range []error{Cluster(context.Background()), Both(context.Background(), supporttest.Installed(t, "0.1.24", supporttest.Kernel24))} {
		if err == nil || errors.Is(err, Err) || !strings.Contains(err.Error(), "no answer") {
			t.Errorf("not what vx said: %v", err)
		}
	}
}

func TestWorker(t *testing.T) {
	if err := Worker(supporttest.Installed(t, "0.1.24", supporttest.Kernel24)); err != nil {
		t.Error(err)
	}
	holds(t, Worker(supporttest.Installed(t, "0.1.29", supporttest.Kernel29)), `this worker has virtax "0.1.29"`, "the guest kernel of virtax")
	holds(t, Worker(supporttest.Installed(t, "0.1.25", supporttest.Kernel24)), `this worker has virtax "0.1.25"`)
	holds(t, Worker(supporttest.Installed(t, "0.1.24", supporttest.Kernel29)), "the guest kernel of virtax")
	holds(t, Worker(supporttest.Installed(t, "", "")), `this worker has virtax ""`, "the guest kernel of virtax")

	for _, name := range []string{"installed-server-version-worker", "installed-guest-version"} {
		dir := supporttest.Installed(t, "0.1.24", supporttest.Kernel24)
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := Worker(dir); !errors.Is(err, os.ErrNotExist) || errors.Is(err, Err) {
			t.Errorf("without %s: %v", name, err)
		}
	}
}

func TestBoth(t *testing.T) {
	supporttest.VX(t, `{"release":"0.1.29"}`, supporttest.Rules16)
	holds(t, Both(context.Background(), supporttest.Installed(t, "0.1.29", supporttest.Kernel29)), "this worker has", "the guest kernel", "the vx here", "rules 16", "runs build")
}

func TestMachine(t *testing.T) {
	m := &vx.Machine{ID: "mch_one"}
	for kind, good := range map[string]bool{"oci": true, "efi": false} {
		if m.Shape.Kind = kind; good != (Machine(m) == nil) {
			t.Errorf("%s: %v", kind, Machine(m))
		}
	}
	holds(t, Machine(m), "mch_one")
}

func TestEvidence(t *testing.T) {
	for _, release := range []string{"", "0.1.24"} {
		if err := Evidence(release); err != nil {
			t.Error(err)
		}
	}
	holds(t, Evidence("0.1.29"), `"0.1.29"`)
}
