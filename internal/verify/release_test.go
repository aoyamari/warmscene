package verify_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/support"
	"github.com/aoyamari/warmscene/internal/verify"
)

// Evidence says which release its points are of. Of another one, nothing more is checked, and nothing is read. That is
// neither accepted nor a fault of the evidence. Evidence from before it was noted is checked as ever.
func TestRelease(t *testing.T) {
	for release, good := range map[string]bool{"": true, support.Release: true, "0.1.29": false} {
		d := sealed(t)
		seal := edited(t, d.Path, func(m *evidence.Manifest) { m.Virtax = release })
		r := verify.Folder(d.Path, seal)
		if r.Accepted() != good || len(r.Problems) > 0 || good != (r.Virtax == "") || good != (r.Pages > 0) {
			t.Errorf("%q: %+v", release, r)
		}
		opened, err := evidence.Open(d.Path)
		if good != (err == nil) || !good && (!errors.Is(err, support.Err) || !strings.Contains(err.Error(), `"0.1.29"`)) {
			t.Errorf("%q: opening says %v", release, err)
		}
		if err == nil {
			opened.Close()
		}
	}
}

// Writing another release into the manifest does not turn changed evidence into evidence nobody can judge.
func TestReleaseDoesNotHideAChange(t *testing.T) {
	d := sealed(t)
	edited(t, d.Path, func(m *evidence.Manifest) { m.Virtax = "0.1.29" })
	if r := verify.Folder(d.Path, d.Seal); r.Accepted() || !strings.Contains(strings.Join(r.Problems, "\n"), "the seal is of another manifest") {
		t.Errorf("%+v", r)
	}
}
