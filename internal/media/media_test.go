package media

import (
	"bytes"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var samplesHere = []string{"t.wav", "t.mp3", "t.m4a", "frag.m4a", "t.ogg", "v.ogg", "t.webm", "live.webm"}

func load(t testing.TB, name string) []byte {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func open(b []byte) (*File, error) { return Open(bytes.NewReader(b), int64(len(b))) }

func near(a, b, by int64) bool { return a-b <= by && b-a <= by }

func TestLengthAndPieces(t *testing.T) {
	want, _ := open(load(t, "t.wav"))
	for _, name := range samplesHere {
		f, err := open(load(t, name))
		if err != nil {
			t.Fatal(name, err)
		}
		if !near(f.Ms, want.Ms, 150) || f.Damaged {
			t.Errorf("%s: %d ms, want %d, damaged %v", name, f.Ms, want.Ms, f.Damaged)
		}
		if f.Rewrite != (name == "live.webm" || name == "frag.m4a") {
			t.Errorf("%s: rewrite %v", name, f.Rewrite)
		}
		// pieces join without a gap and each is a complete file
		at := int64(0)
		for from := int64(0); from < f.Ms; from += 3000 {
			var b bytes.Buffer
			start, err := f.Cut(&b, from, from+3000)
			if err == ErrEmpty { // the last Ogg page began earlier
				break
			}
			if err != nil {
				t.Fatal(name, from, err)
			}
			p, err := open(b.Bytes())
			if err != nil {
				t.Fatal(name, "piece", from, err)
			}
			if !near(start, at, 60) || start < from || start > from+200 && name != "v.ogg" && name != "t.ogg" {
				t.Errorf("%s: piece %d starts at %d, the one before ended at %d", name, from, start, at)
			}
			if p.Rewrite || p.Damaged {
				t.Errorf("%s: piece %d is not clean", name, from)
			}
			at = start + p.Ms
			decode(t, name+" "+strconv.Itoa(int(from)), b.Bytes(), p)
		}
		if !near(at, f.Ms, 100) {
			t.Errorf("%s: pieces end at %d of %d", name, at, f.Ms)
		}
	}
}

// decode compares the length with an independent program when it is installed on the test machine.
func decode(t *testing.T, name string, b []byte, f *File) {
	if testing.Short() || os.Getenv("CHECK_WITH_FFMPEG") == "" {
		return
	}
	p := filepath.Join(t.TempDir(), "x."+f.Ext)
	_ = os.WriteFile(p, b, 0o600)
	out, err := exec.Command("ffmpeg", "-v", "warning", "-i", p, "-f", "s16le", "-ac", "1", "-ar", "8000", "-").Output()
	if err != nil {
		t.Error(name, err)
	}
	if got := int64(len(out)) / 16; !near(got, f.Ms, 130) {
		t.Errorf("%s: decoded %d ms, measured %d", name, got, f.Ms)
	}
	say, _ := exec.Command("ffmpeg", "-v", "warning", "-i", p, "-f", "null", "-").CombinedOutput()
	if s := strings.TrimSpace(string(say)); s != "" && !strings.Contains(s, "Guessed") && !strings.Contains(s, "Estimating") {
		t.Log(name, s)
	}
}

func TestTidy(t *testing.T) {
	for _, name := range []string{"live.webm", "frag.m4a"} {
		f, _ := open(load(t, name))
		var b bytes.Buffer
		if _, err := f.Cut(&b, 0, f.Ms+1000); err != nil {
			t.Fatal(err)
		}
		g, err := open(b.Bytes())
		if err != nil || g.Rewrite || !near(g.Ms, f.Ms, 30) || len(g.packets) != len(f.packets) {
			t.Errorf("%s: %v %+v", name, err, g)
		}
	}
}

func TestCutOffFiles(t *testing.T) {
	for _, name := range samplesHere {
		b := load(t, name)
		f, err := open(b[:len(b)*2/3])
		if name == "t.m4a" { // its samples point behind the end
			if err == nil && !f.Damaged {
				t.Error(name, "not noticed")
			}
			continue
		}
		if err != nil || f.Ms < 4000 || f.Ms > 9500 {
			t.Errorf("%s: %v %+v", name, err, f)
		}
	}
}

func TestOtherFiles(t *testing.T) {
	for _, s := range []string{"", "RIFF", "RIFF....WAVE", "<html><script>alert(1)</script>", "MZ\x90\x00", "ID3", "ID3\x04\x00\x00\x7f\x7f\x7f\x7f", "OggS\x00\x02", "\x1a\x45\xdf\xa3", "\x00\x00\x00\x18ftypM4A ", "\xff\xfb\x90\x00", "#!/bin/sh\n", strings.Repeat("\xff\xfb", 40000), "\xff\xfb" + strings.Repeat("A", 100000), "%PDF-1.7"} {
		if f, err := open([]byte(s)); err == nil {
			t.Errorf("accepted %q: %+v", s[:min(20, len(s))], f)
		}
	}
}

func hostile(t testing.TB, b []byte) {
	f, err := open(b)
	if err != nil {
		return
	}
	if f.Ms < 1 || f.Ms > MaxMs {
		t.Fatal("length", f.Ms)
	}
	var w bytes.Buffer
	_, _ = f.Cut(&w, 0, min(f.Ms, 60000))
	if w.Len() > 40*len(b)+200000 && f.Ext != "wav" {
		t.Fatalf("%d bytes became %d", len(b), w.Len())
	}
	_ = f.Peaks()
}

func TestDamage(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for _, name := range samplesHere {
		src := load(t, name)
		for range 400 {
			b := bytes.Clone(src)
			for range 1 + r.Intn(12) {
				p := r.Intn(len(b))
				if r.Intn(2) == 0 {
					p = r.Intn(min(len(b), 1200)) // the start holds most of the structure
				}
				b[p] = byte(r.Intn(256))
				if r.Intn(4) == 0 && p+8 < len(b) {
					copy(b[p:], [][]byte{{255, 255, 255, 255, 255, 255, 255, 255}, {0, 0, 0, 0}, {127, 255, 255, 255}}[r.Intn(3)])
				}
			}
			if r.Intn(3) == 0 {
				b = b[:r.Intn(len(b))]
			}
			hostile(t, b)
		}
	}
}

func FuzzOpen(f *testing.F) {
	for _, name := range samplesHere {
		f.Add(load(f, name))
	}
	f.Fuzz(func(t *testing.T, b []byte) { hostile(t, b) })
}

func TestWAVKinds(t *testing.T) {
	head := func(format, ch, bits int) []byte {
		b := wavHead(48000, 0)
		b[20], b[22], b[34] = byte(format), byte(ch), byte(bits)
		return b
	}
	for _, x := range [][3]int{{1, 2, 24}, {1, 1, 8}, {3, 2, 32}, {1, 2, 32}} {
		b := append(head(x[0], x[1], x[2]), make([]byte, 48000*x[1]*x[2]/8)...)
		f, err := open(b)
		if err != nil || f.Ms != 1000 {
			t.Fatal(x, err)
		}
		var w bytes.Buffer
		if _, err := f.Cut(&w, 0, 1000); err != nil || w.Len() != 44+32000 {
			t.Error(x, err, w.Len())
		}
		if len(f.Peaks()) != 11 {
			t.Error("peaks", len(f.Peaks()))
		}
	}
	for _, x := range [][3]int{{1, 0, 16}, {1, 200, 16}, {6, 1, 8}, {1, 1, 13}, {3, 1, 16}} {
		if _, err := open(append(head(x[0], x[1], x[2]), make([]byte, 9000)...)); err == nil {
			t.Error("accepted", x)
		}
	}
}
