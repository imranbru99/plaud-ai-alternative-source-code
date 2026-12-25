package app

import (
	"database/sql"
	"embed"
	"encoding/json"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// The demo recordings are invented conversations read by computer voices.
//
//go:embed demo
var demo embed.FS

var firstTemplates = []Row{
	{"name": "Interview", "kind": "interview", "description": "Who somebody is, the story and the quotes", "headings": "Who is speaking: I'm, my name, I run, I work | Name, role and place\nIn short [summary]\nTurning points: accident, began, first, went wrong, remember | What changed for this person?\nQuestions asked [questions]\nFigures and dates [figures]\nMarked moments [marks]\nAgreements about use: leave out, may use, off the record, not print | What may be published?"},
	{"name": "Lecture", "kind": "lecture", "description": "Definitions, examples and what to do next", "headings": "In short [summary]\nDefinitions: defined, means, is called | Terms and what they mean\nExamples: example, for instance, imagine\nFigures [figures]\nQuestions raised [questions]\nTo do: next week, homework, read, write down, bake"},
	{"name": "Sales call", "kind": "sales call", "description": "Need, budget, worries and next steps", "headings": "Reason for the call: looking, problem, loses, need | What is wrong today?\nGood result: result, instead of, would like, colour\nBudget: budget, costs, price, euros | How much, and who decides?\nWorries: worry, careful, afraid, concern\nQuestions asked [questions]\nNext steps [tasks]"},
	{"name": "Site visit", "kind": "site visit", "description": "Condition, danger, measurements and orders", "headings": "Condition: sound, dry, missing, rotten, crack, moved | What state is it in?\nDanger: danger, loose, barrier, safe | Who has to be warned?\nMeasurements and dates [figures]\nMarked moments [marks]\nOrders and next steps [tasks]\nPeople and companies [names]"},
	{"name": "Meeting", "kind": "meeting", "description": "A short record for people who were not there", "headings": "In short [summary]\nDecisions: decided, agreed, we will go with, approved\nTasks [tasks]\nOpen questions [questions]\nFigures and dates [figures]"},
	{"name": "Conversation about health", "kind": "medical", "by_hand": 1, "description": "An empty form. It is never filled automatically", "headings": "Date and people present\nReason for the conversation\nWhat was said\nWhat was agreed\nQuestions for next time"},
}

// starter gives a new workspace its templates.
func (s *service) starter(ws, owner int64) error {
	for _, t := range firstTemplates {
		r := Row{"workspace_id": ws, "created_by": owner, "created_at": platform.Now(), "updated_at": platform.Now()}
		for k, v := range t {
			r[k] = v
		}
		if _, err := s.a.DB.Insert("templates", r); err != nil {
			return err
		}
	}
	return nil
}

// Seed fills the demo workspace.
func Seed(a *platform.App, ws, owner int64) error { return seeder.seed(a, ws, owner) }

var seeder *service // set by Setup, used once by the demo

func (s *service) seed(a *platform.App, ws, owner int64) error {
	if err := s.starter(ws, owner); err != nil {
		return err
	}
	id := func(mail string) int64 { return a.DB.Int("SELECT id FROM users WHERE email=?", mail+"@demo.test") }
	now := platform.Now()
	for _, t := range [][4]string{{"Penhale Slate", "pen hale slate, penhail slate", "organisation", "Supplier for roofs"}, {"Saint Orla", "saint orler, saint ola", "place", ""}, {"Halden Lane", "holden lane, haldane lane", "place", "The boathouse"}, {"Runa Feld", "runa felt, runer feld", "person", "Bell founder"}, {"batten", "baton", "term", "Wood that carries the slates"}} {
		if _, err := a.DB.Insert("terms", Row{"workspace_id": ws, "created_by": owner, "created_at": now, "updated_at": now, "word": t[0], "heard": t[1], "sort": t[2], "note": t[3]}); err != nil {
			return err
		}
	}
	folder := func(user int64, n string) int64 {
		f, _ := a.DB.Insert("folders", Row{"workspace_id": ws, "user_id": user, "name": n, "created_at": now})
		return f
	}
	foundry, bakery := folder(owner, "Foundry article"), folder(owner, "Kitchens")
	folder(owner, "Archive 2025")
	day := func(n int) string { return time.Now().UTC().AddDate(0, 0, -n).Format("2006-01-02") }
	type item struct {
		file, title, kind, place, consent, note, tags, template string
		user, folder                                            int64
		days                                                    int
		all                                                     string
	}
	manager, editor := id("manager"), id("editor")
	for _, x := range []item{
		{"bread", "Why bread rises", "lecture", "Room 4", "announced at the start", "", "course, baking", "Lecture", editor, 0, 9, ""},
		{"oven", "Oven for Brandt Bakery", "sales call", "By phone", "asked and agreed", "Ilse agreed at the start of the call.", "brandt, offer", "Sales call", owner, bakery, 6, "read"},
		{"roof", "Boathouse roof, Halden Lane", "site visit", "Halden Lane", "asked and agreed", "", "halden lane, roof", "Site visit", manager, 0, 3, "edit"},
		{"bell", "Runa Feld on casting bells", "interview", "Feld foundry", "agreed in writing", "Release form signed. The name of the priest stays out.", "foundry, article", "Interview", owner, foundry, 1, ""},
	} {
		rid, err := s.demoRecording(ws, x.file, Row{"user_id": x.user, "folder_id": x.folder, "title": x.title, "kind": x.kind, "place": x.place, "consent": x.consent, "consent_note": x.note, "held_on": day(x.days), "created_at": now - int64(x.days)*86400}, x.tags)
		if err != nil {
			return err
		}
		if x.all != "" {
			_, _ = a.DB.Run("INSERT INTO grants(recording_id,user_id,edits) VALUES(?,0,?)", rid, x.all == "edit")
		}
		r, _ := a.DB.One("SELECT "+recCols+" FROM recordings r WHERE id=?", rid)
		w, _ := a.DB.One("SELECT * FROM workspaces WHERE id=?", ws)
		t, _ := a.DB.One("SELECT * FROM templates WHERE workspace_id=? AND name=?", ws, x.template)
		hs, err := Headings(t.S("headings"))
		if err != nil {
			return err
		}
		n, _ := a.DB.Insert("notes", Row{"recording_id": rid, "title": x.template + ": " + x.title, "kind": x.kind, "created_by": x.user, "created_at": now - int64(x.days)*86400 + 3600, "updated_at": now})
		for i, h := range hs {
			_, _ = a.DB.Insert("sections", Row{"note_id": n, "n": i, "title": h.Title, "hint": h.Hint, "rule": h.Rule})
		}
		note, _ := a.DB.One("SELECT * FROM notes WHERE id=?", n)
		if err := s.fill(w, note, r, "rules"); err != nil {
			return err
		}
		_, _ = a.DB.Run("UPDATE notes SET updated_at=? WHERE id=?", now-int64(x.days)*86400+3600, n)
		if x.file == "oven" {
			token := platform.Token(20)
			_, _ = a.DB.Insert("shares", Row{"workspace_id": ws, "user_id": owner, "recording_id": rid, "note_id": n, "sound": 0, "label": "For the workshop", "hash": platform.Hash(token), "sealed": a.Seal(token), "expires_at": now + 9*86400, "opened": 3, "last_opened": now - 7000, "created_at": now - 5*86400})
		}
	}
	ls, _, err := ParseTranscript("Ada: The hall is free on the first Friday of every month.\nBen: Then we agreed on the first Friday, starting in January.\nAda: Who will bring the projector?\nBen: I will ask the school. We need to know by Monday.\nAda: Entry stays at 4 euros, and children come in free.")
	if err != nil {
		return err
	}
	return s.tx(func(t *sql.Tx) error {
		rid, err := insert(t, "recordings", Row{"workspace_id": ws, "user_id": owner, "title": "Film club, planning evening", "kind": "meeting", "source": "text", "state": "done", "timed": 0, "consent": "not clear yet", "held_on": day(12), "created_at": now - 12*86400, "updated_at": now})
		if err != nil {
			return err
		}
		if err := setTags(t, rid, "film club"); err != nil {
			return err
		}
		return putLines(t, rid, 0, 0, ls)
	})
}

func (s *service) demoRecording(ws int64, file string, r Row, tags string) (int64, error) {
	sound, err := demo.ReadFile("demo/" + file + ".ogg")
	if err != nil {
		return 0, err
	}
	b, err := demo.ReadFile("demo/" + file + ".json")
	if err != nil {
		return 0, err
	}
	var in struct {
		Lines []struct {
			Start, End int64
			Who, Text  string
		}
		Peaks []int
		Marks [][2]any
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return 0, err
	}
	stored := platform.Token(16)
	if err := s.media.WriteFile(stored, sound, 0o600); err != nil {
		return 0, err
	}
	info, err := s.examine(stored)
	if err != nil {
		return 0, err
	}
	peaks := []byte{}
	for _, p := range in.Peaks {
		peaks = append(peaks, byte(p))
	}
	for k, v := range (Row{"workspace_id": ws, "source": "upload", "file": info.file, "type": info.kind, "bytes": info.bytes, "ms": info.ms, "peaks": peaks, "lang": "en", "state": "done", "updated_at": platform.Now()}) {
		r[k] = v
	}
	ls := []Line{}
	for _, l := range in.Lines {
		ls = append(ls, Line{Start: l.Start, End: l.End, Who: l.Who, Text: l.Text})
	}
	var id int64
	err = s.tx(func(t *sql.Tx) error {
		var err error
		if id, err = insert(t, "recordings", r); err != nil {
			return err
		}
		if err := setTags(t, id, tags); err != nil {
			return err
		}
		for _, m := range in.Marks {
			if _, err := insert(t, "marks", Row{"recording_id": id, "at_ms": Row{"n": m[0]}.I("n"), "label": m[1]}); err != nil {
				return err
			}
		}
		return putLines(t, id, 0, 0, ls)
	})
	return id, err
}
