package app

import (
	"bytes"
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/media"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
	"github.com/imranbru99/plaud-ai-alternative-source-code/web"
)

func start(t *testing.T) (*service, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	cfg, err := platform.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Demo = true
	a, err := platform.New(cfg, Brand, web.FS)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = a.DB.Close() })
	if err := Setup(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := a.SeedDemo(Seed); err != nil {
		t.Fatal(err)
	}
	return seeder, dir
}

func TestSubtitlesWithMarkup(t *testing.T) {
	src := "WEBVTT\n\nSTYLE\n::cue { color: red }\n\nNOTE nothing\n\n1\n00:00:01.500 --> 00:00:04.000 align:start\n<v.loud Ada Lind><i>Good</i> <00:00:02.000><c.x>morning</c> &lt;b&gt;\n\n00:05.000 --> 00:07.250\n<v Ben>Two</v> <v Ada Lind>voices\n\n01:00:00.000 --> 01:00:01.000\n{\\an8}<script>alert(1)</script> 3 < 4\n"
	ls, timed, err := ParseTranscript(src)
	if err != nil || !timed || len(ls) != 4 {
		t.Fatalf("%v %v %+v", err, timed, ls)
	}
	if ls[0].Who != "Ada Lind" || ls[0].Text != "Good morning <b>" || ls[0].Start != 1500 || ls[0].End != 4000 {
		t.Errorf("first: %+v", ls[0])
	}
	if ls[1].Who != "Ben" || ls[1].Text != "Two" || ls[2].Who != "Ada Lind" || ls[2].Text != "voices" || ls[2].Start != 5000 {
		t.Errorf("voices: %+v", ls[1:3])
	}
	if ls[3].Text != "alert(1) 3 < 4" || ls[3].Start != 3600000 {
		t.Errorf("markup: %+v", ls[3])
	}
	srt := "\ufeff1\r\n00:00:00,000 --> 00:00:02,5\r\nAda: One\r\n2\r\n00:00:02,500 --> 00:00:04,000\r\nAda: Two\r\n\r\n3\r\n00:00:09,000 --> 00:00:08,000\r\nBen: Backwards"
	ls, _, err = ParseTranscript(srt)
	if err != nil || len(ls) != 3 || ls[0].Text != "One" || ls[0].Who != "Ada" || ls[0].End != 2500 || ls[2].End < ls[2].Start {
		t.Errorf("srt: %v %+v", err, ls)
	}
}

func TestExportComesBack(t *testing.T) {
	in := []Line{{Start: 0, End: 1500, Who: "Ada <x>", Text: "a --> b & <i>c</i>"}, {Start: 1500, End: 3601234, Who: "Ben", Text: "Second"}}
	for _, f := range []string{"srt", "vtt"} {
		out := Export(in, f, true)
		if strings.Count(out, "-->") != 2 {
			t.Errorf("%s: the text opens a cue: %q", f, out)
		}
		if f == "vtt" && strings.Contains(out, "<i>") {
			t.Errorf("markup in vtt: %q", out)
		}
		ls, _, err := ParseTranscript(out)
		if err != nil || len(ls) != 2 || ls[1].End != 3601234 || ls[1].Who != "Ben" || ls[1].Text != "Second" {
			t.Errorf("%s: %v %+v", f, err, ls)
		}
	}
	if txt := Export(in, "txt", true); !strings.Contains(txt, "[00:00:01] Ben: Second") {
		t.Errorf("txt: %q", txt)
	}
}

func TestPlainText(t *testing.T) {
	ls, timed, err := ParseTranscript("[0:05] Ada: Hello\n[1:02:03] Ben: Late\n")
	if err != nil || !timed || len(ls) != 2 || ls[0].Start != 5000 || ls[1].Start != 3723000 || ls[1].Who != "Ben" {
		t.Errorf("%v %v %+v", err, timed, ls)
	}
	if ls, timed, _ = ParseTranscript("Note: only one label here\nand a line\nand another"); timed || ls[0].Who != "" {
		t.Errorf("a single label became a speaker: %+v", ls)
	}
	for _, bad := range []string{"", "  \n", "a\x00b", "WEBVTT\n\n"} {
		if _, _, err := ParseTranscript(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	long := strings.Repeat("Straße läuft weiter. ", 3000)
	ls, _, err = ParseTranscript(long)
	if err != nil || len(ls) < 100 {
		t.Fatalf("%v %d", err, len(ls))
	}
	n := 0
	for _, l := range ls {
		n += len(strings.Fields(l.Text))
	}
	if n != 9000 {
		t.Errorf("words were lost: %d", n)
	}
}

func TestUnderstand(t *testing.T) {
	ls, err := understand([]byte(`{"text":"x","segments":[{"start":0.5,"end":2,"text":" Hello there ","speaker":0},{"start":2,"end":1e99,"text":"Bye","speaker":"B"}],"words":[{"word":"Hello","start":0.5,"end":1},{"word":"there","start":1,"end":1.9},{"word":"Bye","start":2.1,"end":2.5}]}`), 3000)
	if err != nil || len(ls) != 2 || ls[0].Text != "Hello there" || ls[0].Who != "Speaker 1" || len(ls[0].Times) != 2 || ls[1].Who != "Speaker B" || ls[1].Times[0] != [2]int64{2100, 2500} {
		t.Errorf("%v %+v", err, ls)
	}
	if ls, err = understand([]byte(`{"text":"No times."}`), 4000); err != nil || len(ls) != 1 || ls[0].End != 4000 {
		t.Errorf("%v %+v", err, ls)
	}
	for _, bad := range []string{"", "<html>", "[]", "{}", `{"segments":"x"}`} {
		if _, err := understand([]byte(bad), 1000); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if ls, err = understand([]byte(`{"text":"","segments":[]}`), 1000); err != nil || len(ls) != 0 {
		t.Errorf("silence: %v %+v", err, ls)
	}
}

// wavOf makes a sound file of this many seconds at 8 kHz, one byte for a sample.
func wavOf(sec int) []byte {
	n := sec * 8000
	le := func(v, k int) (b []byte) {
		for range k {
			b, v = append(b, byte(v)), v>>8
		}
		return
	}
	b := append([]byte("RIFF"), le(36+n, 4)...)
	b = append(append(append(b, "WAVEfmt "...), le(16, 4)...), 1, 0, 1, 0)
	b = append(append(append(b, le(8000, 4)...), le(8000, 4)...), 1, 0, 8, 0)
	return append(append(append(b, "data"...), le(n, 4)...), bytes.Repeat([]byte{128}, n)...)
}

func TestPlanCutsAtQuietPlaces(t *testing.T) {
	b := wavOf(1000)
	m, err := media.Open(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	peaks := bytes.Repeat([]byte{200}, 10000)
	for i := 2950; i < 2960; i++ {
		peaks[i] = 1
	}
	cuts := plan(m, 300000, peaks)
	if cuts[0] != 0 || cuts[1] < 295000 || cuts[1] > 296000 || cuts[len(cuts)-1] < m.Ms {
		t.Errorf("cuts %v", cuts)
	}
	for i := 1; i < len(cuts); i++ {
		if cuts[i] <= cuts[i-1] {
			t.Fatalf("cuts do not grow: %v", cuts)
		}
	}
	if got := plan(m, 1200000, nil); len(got) != 2 {
		t.Errorf("a short recording was cut: %v", got)
	}
}

func TestHeadingsAndCorrections(t *testing.T) {
	hs, err := Headings("Budget: price, cost | How much?\nIn short [summary]\n\n")
	if err != nil || len(hs) != 2 || hs[0].Rule != "price, cost" || hs[0].Hint != "How much?" || hs[1].Title != "In short" {
		t.Errorf("%v %+v", err, hs)
	}
	for _, bad := range []string{"X [nonsense]", ": words", strings.Repeat("a\n", 31)} {
		if _, err := Headings(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	cs := corrections([]Row{{"word": "Penhale", "heard": "pen hale, penhail"}, {"word": "$1 a+b", "heard": "dollar"}})
	if got := correct(cs, "Ask PEN HALE, not openhailed. İİ penhail; dollar"); got != "Ask Penhale, not openhailed. İİ Penhale; $1 a+b" {
		t.Errorf("%q", got)
	}
}

func TestMapEscapes(t *testing.T) {
	svg := drawMap(`<script>"x"`, []Row{{"title": "A&B</text><script>", "items": []Row{{"text": "<img onerror=x>", "at_ms": int64(5), "recording_id": int64(1)}}}}, false)
	if strings.Contains(svg, "<script") || strings.Contains(svg, "<img") {
		t.Error(svg)
	}
}

// Everything a person said must be gone from the disk after a recording is deleted.
func TestDeleteLeavesNothing(t *testing.T) {
	s, dir := start(t)
	db := s.a.DB
	id := db.Int("SELECT id FROM recordings WHERE title LIKE 'Runa Feld%'")
	file, _ := db.One("SELECT file FROM recordings WHERE id=?", id)
	_, _ = db.Run("UPDATE lines SET text='zanzibarquartz '||text WHERE recording_id=?", id)
	_, _ = db.Run("UPDATE items SET text='zanzibarquartz '||text WHERE recording_id=?", id)
	_, _ = db.Run("INSERT INTO marks(recording_id,at_ms,label) VALUES(?,1,'zanzibarquartz')", id)
	s.settle()
	if !onDisk(t, dir, "zanzibarquartz") {
		t.Fatal("the word is not on the disk before, so the test shows nothing")
	}
	if err := s.destroy(id); err != nil {
		t.Fatal(err)
	}
	s.settle()
	for _, w := range []string{"zanzibarquartz", "zanzibarquart", "vicar", "priest stays out"} {
		if onDisk(t, dir, w) {
			t.Errorf("%q is still on the disk", w)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "media", file.S("file"))); !os.IsNotExist(err) {
		t.Error("the sound is still there")
	}
	for _, x := range []string{"lines", "marks", "pieces", "notes", "shares", "tags", "grants"} {
		if n := db.Int("SELECT COUNT(*) FROM "+x+" WHERE recording_id=?", id); n > 0 {
			t.Errorf("%d rows left in %s", n, x)
		}
	}
	if n := db.Int("SELECT COUNT(*) FROM find WHERE find MATCH 'zanzibarquartz'"); n > 0 {
		t.Error("the search still knows the word")
	}
	if n := db.Int("SELECT COUNT(*) FROM items WHERE section_id NOT IN(SELECT id FROM sections)"); n > 0 {
		t.Error("lines of notes are left")
	}
}

func onDisk(t *testing.T, dir, word string) bool {
	t.Helper()
	hit := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			hit = hit || bytes.Contains(bytes.ToLower(b), []byte(word))
		}
		return nil
	})
	return hit
}

func TestKeepingRules(t *testing.T) {
	s, _ := start(t)
	db, now, day := s.a.DB, platform.Now(), int64(86400)
	ws := db.Int("SELECT workspace_id FROM recordings LIMIT 1")
	count := func(q string) int64 { return db.Int("SELECT COUNT(*) FROM recordings WHERE " + q) }
	_, _ = db.Run("UPDATE recordings SET created_at=?", now-10*day)
	_, _ = db.Run("UPDATE recordings SET hold=1 WHERE title LIKE 'Oven%'")
	_, _ = db.Run("INSERT INTO keeping(workspace_id,sound_days,all_days,holds,starts_at) VALUES(?,5,20,1,?)", ws, now+day)
	s.sweep(now)
	if count("file<>''") != 4 {
		t.Fatal("a rule acted before its start")
	}
	s.sweep(now + day + 1)
	if count("file<>''") != 1 || count("1") != 5 || db.Int("SELECT COUNT(*) FROM lines") == 0 {
		t.Fatalf("sound rule: %d with sound of %d", count("file<>''"), count("1"))
	}
	s.sweep(now + 11*day)
	if count("1") != 1 || count("title LIKE 'Oven%'") != 1 {
		t.Fatalf("%d recordings left", count("1"))
	}
	_, _ = db.Run("UPDATE keeping SET holds=0")
	s.sweep(now + 11*day)
	if count("1") != 0 {
		t.Error("an exemption held although the rules allow none")
	}
	if d, _ := s.media.Open("."); d != nil {
		if fs, _ := d.ReadDir(-1); len(fs) != 0 {
			t.Errorf("%d files left", len(fs))
		}
		_ = d.Close()
	}
}

func TestPeopleWhoLeft(t *testing.T) {
	s, _ := start(t)
	db, now := s.a.DB, platform.Now()
	ed := db.Int("SELECT id FROM users WHERE email='editor@demo.test'")
	if _, err := db.Run("DELETE FROM members WHERE user_id=?", ed); err != nil {
		t.Fatal(err)
	}
	mine := func() int64 { return db.Int("SELECT COUNT(*) FROM recordings WHERE user_id=?", ed) }
	s.sweep(now)
	s.sweep(now + 29*86400)
	if mine() != 1 {
		t.Fatal("deleted too early")
	}
	s.sweep(now + 31*86400)
	if mine() != 0 {
		t.Error("a recording nobody can open is still there")
	}
}

func FuzzParseTranscript(f *testing.F) {
	f.Add("WEBVTT\n\n00:01.000 --> 00:02.000\n<v A>b</v>")
	f.Add("[0:01] A: b\nİ: c")
	f.Fuzz(func(t *testing.T, s string) {
		ls, timed, err := ParseTranscript(s)
		if err != nil {
			return
		}
		for _, l := range ls {
			if l.End < l.Start || l.Text == "" || l.Start < 0 {
				t.Fatalf("%+v", l)
			}
		}
		for _, x := range []string{"srt", "vtt", "txt"} {
			_ = Export(ls, x, timed)
		}
	})
}

func TestRandomPieces(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	b := wavOf(400)
	m, err := media.Open(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		peaks := make([]byte, r.Intn(5000))
		_, _ = r.Read(peaks)
		cuts := plan(m, int64(1+r.Intn(400))*1000, peaks)
		for i := 1; i < len(cuts); i++ {
			if cuts[i] <= cuts[i-1] {
				t.Fatalf("%v", cuts)
			}
		}
	}
}
