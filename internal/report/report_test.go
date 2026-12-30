package report

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aoyamari/warmscene/internal/evidence"
	"github.com/aoyamari/warmscene/internal/guest"
	"github.com/aoyamari/warmscene/internal/pool"
	"github.com/aoyamari/warmscene/internal/scene"
)

func drawnPage(t *testing.T, name string) string {
	t.Helper()
	p := &guest.Process{PID: 7, Name: name, Command: []string{name}, Started: 1}
	d := &scene.Diff{A: &scene.Moment{ID: "a", Kernel: &guest.Kernel{}}, B: &scene.Moment{ID: "b", Kernel: &guest.Kernel{Processes: []*guest.Process{p}}}}
	for _, at := range []uint64{0, 4096, 70000 * 4096} {
		d.Pages = append(d.Pages, scene.Page{Change: pool.Change{At: at}, Now: guest.Page{Kind: guest.KindTable, Process: p}})
	}
	d.Pages = append(d.Pages, scene.Page{Change: pool.Change{At: 5 * 4096}, Now: guest.Page{Kind: guest.KindFree}})
	m := &evidence.Manifest{Machine: "mch_1 " + name, Why: name, Points: []evidence.Point{{Label: "P0"}, {Label: "P1", Memory: []evidence.Region{{Size: 1 << 29}}}}}
	var out strings.Builder
	if err := Write(&out, m, "5ea1", nil, []Step{{From: "P0", To: "P1", Diff: d, Summary: scene.Summarize(d, nil)}}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestPlaces(t *testing.T) {
	var got struct {
		Memory uint64
		Steps  []struct {
			Rows   []struct{ Name string }
			Memory struct{ At, Row string }
		}
	}
	text := regexp.MustCompile(`(?s)id="data">(.*?)</script>`).FindStringSubmatch(drawnPage(t, "ran"))[1]
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	read := func(s string) (out []uint32) {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		for ; len(b) > 0; b = b[4:] {
			out = append(out, binary.LittleEndian.Uint32(b))
		}
		return out
	}
	s := got.Steps[0]
	if at := read(s.Memory.At); got.Memory != 1<<29 || !slices.Equal(at, []uint32{0, 1, 70000, 5}) {
		t.Error(got.Memory, at)
	}
	for i, r := range read(s.Memory.Row) {
		if want := []string{"ran", "ran", "ran", "free memory that something wrote and gave back"}[i]; s.Rows[r].Name != want {
			t.Errorf("page %d is in the row of %q", i, s.Rows[r].Name)
		}
	}
}

// Names come from a machine an intruder may have had. None may become a part of the page, and the page asks for nothing.
func TestHostileNames(t *testing.T) {
	good := drawnPage(t, "ran")
	bad := drawnPage(t, `</script><script>alert(1)</script><img src=http://x.test/ onerror=alert(1)>{{script}}{{data}}`)
	tags := regexp.MustCompile(`<[/a-zA-Z!][^>]*>`)
	if a, b := tags.FindAllString(good, -1), tags.FindAllString(bad, -1); !slices.Equal(a, b) {
		t.Errorf("a name changed the page: %d tags and %d", len(a), len(b))
	}
	if strings.Contains(good, "://") || strings.Contains(good, "@import") {
		t.Error("the page asks for something")
	}
	for _, kind := range []string{"script", "style"} {
		inside := regexp.MustCompile(`(?s)<` + kind + `>(.*?)</` + kind + `>`).FindStringSubmatch(good)[1]
		if !strings.Contains(good, kind+"-src 'sha256-"+hash(inside)+"'") {
			t.Errorf("the page does not let its own %s run", kind)
		}
	}
}
