// Package supporttest makes what a worker and its cluster say about their version, for tests.
package supporttest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Good is what virtax 0.1.24 answers, word for word: to vx version, and to vx cluster version.
const (
	GoodVX      = `{"commit": "f7e1cdbd367136525934cd8ce0f84f4637a5a61b", "release": "0.1.24"}`
	GoodCluster = `{"build":"725b80e7220e75ca","differing":[],"rules":12}`
)

// Rules16 has the form and the rules of an answer from virtax 0.1.29, by its source. The build in it is made up.
const Rules16 = `{"build":"5d0c2a9e13f7b846","differing":[],"rules":16}`

// VX puts a vx on the PATH that gives these answers about versions and notes what it was asked. Anything else it refuses.
// It gives back what reads the notes: a line for each time. The machine it knows boots virtax's own kernel.
func VX(t testing.TB, version, cluster string) (asked func() []string) {
	t.Helper()
	return VXWith(t, version, cluster, "oci")
}

// VXWith is VX with a machine of another kind.
func VXWith(t testing.TB, version, cluster, kind string) (asked func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "asked")
	script := `#!/bin/sh
echo "$*" >>'` + log + `'
case "$*" in
"version --json") echo '` + version + `' ;;
"cluster version --json") echo '` + cluster + `' ;;
"machine get "*) echo '{"id":"mch_one","name":"shop","shape":{"kind":"` + kind + `"}}' ;;
"point get "*) echo '{"id":"pnt_one","ready":true}' ;;
*) echo '{"failure":"invalid","reason":"this vx only tells versions"}'; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "vx"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() []string {
		b, err := os.ReadFile(log)
		if err != nil {
			return nil // it was never run
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// The guest kernels of two releases, by the SHA-256 in guest/linux/sums of virtax's source.
const (
	Kernel24 = "083012a21897a720f8431fe8e37fca999cd57e200e3073668d339a76a21eae30"
	Kernel29 = "3761f715fc7f8e49eb4c821bfccde49d72b8faa4abf1356f13c01c6aab4b539c"
)

// Installed makes a folder with the notes of virtax's installer.
func Installed(t testing.TB, release, kernel string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"installed-server-version-worker": release + "\n868d079c3f688821cd9a5149b92b7d67ed378720f3f26f6e4428910188a92af7  /usr/local/bin/virtax-worker\n",
		"installed-guest-version": release + "\nd73554f9ee17dcb30fbf31a9358fa2e81edfd7121961be0ea9a393cb343551d1  /usr/share/virtax/guest/assets/kernel/virtax_guest.ko\n" +
			kernel + "  /usr/share/virtax/guest/bzImage\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Worker makes a folder with all that Warmscene looks at on a worker before it captures a point: what Installed makes, a
// pool.img, and worker, which is a record with nothing in it yet.
func Worker(t testing.TB, release, kernel string) string {
	t.Helper()
	dir := Installed(t, release, kernel)
	for _, name := range []string{"log", "state.rows"} {
		if err := os.MkdirAll(filepath.Join(dir, "worker", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "pool.img"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}
