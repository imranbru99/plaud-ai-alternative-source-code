package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

func (s *service) lineRoutes() {
	a := s.a
	a.Member("POST /app/write", "editor", func(c *platform.Ctx) error {
		id, err := s.write(c, c.F, sent(c))
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/recordings/%d", id), "Transcript saved.")
	})
	a.Member("POST /app/recordings/{id}/transcript", "editor", func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		n, err := s.replace(r, sent(c), c.F("replace") == "1")
		if err != nil {
			return err
		}
		return c.Go(at(r), fmt.Sprintf("%d lines imported.", n))
	})
	a.Member("POST /app/recordings/{id}/lines", "editor", answers(func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		text := platform.Trunc(lineLen, clean(c.F("text")))
		if text == "" {
			return platform.UserError("Write something first.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM lines WHERE recording_id=?", r.I("id")) >= maxLines {
			return platform.UserError("The transcript has 20,000 lines already.")
		}
		start, end := Row{"n": c.F("start_ms")}.I("n"), Row{"n": c.F("end_ms")}.I("n")
		if !r.B("timed") || r.S("file") == "" {
			start = a.DB.Int("SELECT COALESCE(MAX(end_ms),0) FROM lines WHERE recording_id=?", r.I("id"))
			end = start
		}
		if start = max(0, start); r.I("ms") > 0 {
			start = min(start, r.I("ms"))
		}
		pos := a.DB.Int("SELECT COALESCE(MAX(pos),0)+1 FROM lines WHERE recording_id=?", r.I("id"))
		id, err := a.DB.Insert("lines", Row{"recording_id": r.I("id"), "pos": pos, "start_ms": start, "end_ms": min(max(start, end), start+600000), "speaker": name(c.F("speaker")), "text": text, "edited": 1})
		if err != nil {
			return err
		}
		_, _ = a.DB.Run("UPDATE recordings SET edited=1,updated_at=? WHERE id=?", platform.Now(), r.I("id"))
		return c.JSON(201, Row{"id": id})
	}))
	a.Member("POST /app/recordings/{id}/lines/{line}", "editor", answers(s.changeLine))
	a.Member("POST /app/recordings/{id}/speakers", "editor", func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		from, to := c.F("from"), name(c.F("to"))
		if to == "" {
			return platform.UserError("Write a name.")
		}
		n, err := a.DB.Changed("UPDATE lines SET speaker=? WHERE recording_id=? AND speaker=?", to, r.I("id"), from)
		if err != nil {
			return err
		}
		_, _ = a.DB.Run("UPDATE recordings SET edited=1,updated_at=? WHERE id=?", platform.Now(), r.I("id"))
		return c.Go(at(r), fmt.Sprintf("%s now speaks %d lines.", to, n))
	})
	a.Member("POST /app/recordings/{id}/correct", "editor", func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		n, err := s.correctAll(c.WSID(), r.I("id"))
		if err != nil {
			return err
		}
		if n == 0 {
			return c.Go(at(r), "Nothing to correct.")
		}
		return c.Go(at(r), fmt.Sprintf("%d lines corrected with the word list.", n))
	})
	a.Member("POST /app/recordings/{id}/marks", "editor", answers(func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		ms := Row{"n": c.F("at_ms")}.I("n")
		if r.I("ms") == 0 || ms < 0 || ms > r.I("ms")+1000 {
			return platform.UserError("This moment is not in the recording.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM marks WHERE recording_id=?", r.I("id")) >= 500 {
			return platform.UserError("The recording has 500 marks already.")
		}
		label := platform.Trunc(200, clean(c.F("label")))
		id, err := a.DB.Insert("marks", Row{"recording_id": r.I("id"), "at_ms": min(ms, r.I("ms")), "label": label})
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"id": id, "at_ms": ms, "label": label, "clock": Clock(ms)})
	}))
	a.Member("POST /app/recordings/{id}/marks/{mark}/delete", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		if _, err := a.DB.Run("DELETE FROM marks WHERE id=? AND recording_id=?", c.ID("mark"), r.I("id")); err != nil {
			return err
		}
		return done(c, at(r), "Mark removed.")
	})
}

// quiet loads a recording for editing. While pieces are still arriving nobody changes the text.
func (s *service) quiet(c *platform.Ctx) (Row, error) {
	r, err := s.recording(c, c.ID("id"), edits)
	if err == nil && r.S("state") == "running" {
		err = platform.UserError("The transcript is still being written. Wait until it is finished or stop it first.")
	}
	return r, err
}

// sent returns a transcript from a text field or a file.
func sent(c *platform.Ctx) string {
	if f, _, err := c.R.FormFile("file"); err == nil {
		defer f.Close()
		if b, err := io.ReadAll(io.LimitReader(f, maxText+1)); err == nil && len(b) > 0 {
			return string(b)
		}
	}
	return c.R.FormValue("text")
}

// write creates a recording without sound from a typed or imported transcript.
func (s *service) write(c *platform.Ctx, get func(string) string, text string) (int64, error) {
	d, err := s.details(c, func(k string) string {
		if v := get(k); v != "" || k != "consent" {
			return v
		}
		return "not clear yet"
	})
	if err != nil {
		return 0, err
	}
	if d.S("title") == "" {
		return 0, platform.UserError("Give the transcript a title.")
	}
	ls, timed := []Line{}, false
	if strings.TrimSpace(text) != "" {
		if ls, timed, err = ParseTranscript(text); err != nil {
			return 0, err
		}
	}
	if len(ls) == 0 {
		return 0, platform.UserError("Paste a transcript or choose a file.")
	}
	var id int64
	err = s.tx(func(t *sql.Tx) error {
		rec := Row{"workspace_id": c.WSID(), "user_id": c.UID(), "source": "text", "state": "done", "timed": timed, "folder_id": d.I("folder_id"), "created_at": platform.Now(), "updated_at": platform.Now()}
		for _, k := range []string{"title", "kind", "held_on", "place", "consent", "consent_note", "lang"} {
			rec[k] = d.S(k)
		}
		var err error
		if id, err = insert(t, "recordings", rec); err != nil {
			return err
		}
		if err := setTags(t, id, d.S("tags")); err != nil {
			return err
		}
		return putLines(t, id, 0, 0, ls)
	})
	if err == nil {
		c.Audit("recording.write", fmt.Sprint(id))
	}
	return id, err
}

// replace puts an imported transcript under a recording.
func (s *service) replace(r Row, text string, sure bool) (int, error) {
	ls, timed, err := ParseTranscript(text)
	if err != nil {
		return 0, err
	}
	id := r.I("id")
	if !sure && s.a.DB.Int("SELECT COUNT(*) FROM lines WHERE recording_id=?", id) > 0 {
		return 0, platform.UserError("There is a transcript already. Tick the box to replace it.")
	}
	return len(ls), s.tx(func(t *sql.Tx) error {
		if _, err := t.Exec("DELETE FROM lines WHERE recording_id=?", id); err != nil {
			return err
		}
		if _, err := t.Exec("DELETE FROM pieces WHERE recording_id=?", id); err != nil {
			return err
		}
		if _, err := t.Exec("UPDATE recordings SET state='done',problem='',run='',timed=?,edited=1,updated_at=? WHERE id=?", timed, platform.Now(), id); err != nil {
			return err
		}
		return putLines(t, id, 0, 0, ls)
	})
}

func putLines(t *sql.Tx, id, piece, offset int64, ls []Line) error {
	st, err := t.Prepare("INSERT INTO lines(recording_id,piece,pos,start_ms,end_ms,speaker,text,times) VALUES(?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer st.Close()
	for i, l := range ls {
		times := ""
		if len(l.Times) > 0 && len(l.Times) == len(strings.Fields(l.Text)) {
			for k := range l.Times {
				l.Times[k][0], l.Times[k][1] = l.Times[k][0]+offset, l.Times[k][1]+offset
			}
			b, _ := json.Marshal(l.Times)
			times = string(b)
		}
		if _, err := st.Exec(id, piece, i, l.Start+offset, l.End+offset, l.Who, l.Text, times); err != nil {
			return err
		}
	}
	return nil
}

// changeLine corrects, splits, joins or deletes one line.
func (s *service) changeLine(c *platform.Ctx) error {
	r, err := s.quiet(c)
	if err != nil {
		return err
	}
	id, do := r.I("id"), c.F("do")
	l, err := s.a.DB.One("SELECT * FROM lines WHERE id=? AND recording_id=?", c.ID("line"), id)
	if err != nil {
		return err
	}
	if l == nil {
		return platform.ErrNotFound
	}
	if was, ok := c.R.Form["was"]; ok && was[0] != l.S("text") {
		return c.JSON(409, Row{"error": "Somebody else changed this line in the meantime.", "text": l.S("text"), "speaker": l.S("speaker")})
	}
	who := l.S("speaker")
	if _, ok := c.R.Form["speaker"]; ok {
		who = name(c.F("speaker"))
	}
	err = s.tx(func(t *sql.Tx) error {
		switch do {
		case "delete":
			if _, err := t.Exec("DELETE FROM lines WHERE id=?", l.I("id")); err != nil {
				return err
			}
		case "split":
			rs := []rune(l.S("text"))
			n := int(Row{"n": c.F("at")}.I("n"))
			if n <= 0 || n >= len(rs) {
				return platform.UserError("Put the cursor between two words.")
			}
			a, b := clean(string(rs[:n])), clean(string(rs[n:]))
			if a == "" || b == "" {
				return platform.UserError("Put the cursor between two words.")
			}
			start, end := l.I("start_ms"), l.I("end_ms")
			mid := start + (end-start)*int64(n)/int64(len(rs))
			ta, tb := splitTimes(l.S("times"), len(strings.Fields(a)))
			if len(tb) > 0 {
				mid = tb[0][0]
			}
			if _, err := t.Exec("UPDATE lines SET pos=pos+1 WHERE recording_id=? AND start_ms=? AND pos>?", id, start, l.I("pos")); err != nil {
				return err
			}
			if _, err := t.Exec("UPDATE lines SET text=?,end_ms=?,times=?,edited=1 WHERE id=?", a, mid, timesText(ta), l.I("id")); err != nil {
				return err
			}
			if _, err := insert(t, "lines", Row{"recording_id": id, "piece": l.I("piece"), "pos": l.I("pos") + 1, "start_ms": mid, "end_ms": end, "speaker": l.S("speaker"), "text": b, "times": timesText(tb), "edited": 1}); err != nil {
				return err
			}
		case "join":
			var p struct {
				id         int64
				end        int64
				text, time string
			}
			err := t.QueryRow("SELECT id,end_ms,text,times FROM lines WHERE recording_id=?1 AND (start_ms,pos,id)<(?2,?3,?4) ORDER BY start_ms DESC,pos DESC,id DESC LIMIT 1", id, l.I("start_ms"), l.I("pos"), l.I("id")).Scan(&p.id, &p.end, &p.text, &p.time)
			if err == sql.ErrNoRows {
				return platform.UserError("There is no line before this one.")
			} else if err != nil {
				return err
			}
			if len(p.text)+len(l.S("text")) > lineLen {
				return platform.UserError("The joined line would be too long.")
			}
			ta, _ := splitTimes(p.time, 1<<30)
			tb, _ := splitTimes(l.S("times"), 1<<30)
			both := append(ta, tb...)
			if len(ta) == 0 || len(tb) == 0 {
				both = nil
			}
			if _, err := t.Exec("UPDATE items SET line_id=? WHERE line_id=?", p.id, l.I("id")); err != nil {
				return err
			}
			if _, err := t.Exec("UPDATE lines SET text=?,end_ms=?,times=?,edited=1 WHERE id=?", p.text+" "+l.S("text"), max(p.end, l.I("end_ms")), timesText(both), p.id); err != nil {
				return err
			}
			if _, err := t.Exec("DELETE FROM lines WHERE id=?", l.I("id")); err != nil {
				return err
			}
		default:
			text := platform.Trunc(lineLen, clean(c.F("text")))
			if text == "" {
				return platform.UserError("A line cannot be empty. Delete it instead.")
			}
			times := l.S("times")
			if len(strings.Fields(text)) != len(strings.Fields(l.S("text"))) {
				times = "" // the words moved, so their places are estimated from now on
			}
			if _, err := t.Exec("UPDATE lines SET text=?,speaker=?,times=?,edited=1 WHERE id=?", text, who, times, l.I("id")); err != nil {
				return err
			}
		}
		_, err := t.Exec("UPDATE recordings SET edited=1,updated_at=? WHERE id=?", platform.Now(), id)
		return err
	})
	if err != nil {
		return err
	}
	return c.JSON(200, Row{"ok": true})
}

func splitTimes(s string, n int) (a, b [][2]int64) {
	if s == "" || json.Unmarshal([]byte(s), &a) != nil {
		return nil, nil
	}
	n = min(n, len(a))
	return slices.Clone(a[:n]), slices.Clone(a[n:])
}

func timesText(t [][2]int64) string {
	if len(t) == 0 {
		return ""
	}
	return toJSON(t)
}

func (s *service) terms(ws int64) []Row {
	rs, _ := s.a.DB.All("SELECT word,heard FROM terms WHERE workspace_id=? ORDER BY id LIMIT 2000", ws)
	return rs
}

func (s *service) correctAll(ws, id int64) (int, error) {
	cs := corrections(s.terms(ws))
	rows, err := s.lines(id)
	if err != nil {
		return 0, err
	}
	n := 0
	err = s.tx(func(t *sql.Tx) error {
		for _, l := range rows {
			fixed := platform.Trunc(lineLen, correct(cs, l.S("text")))
			if fixed == l.S("text") {
				continue
			}
			n++
			times := l.S("times")
			if len(strings.Fields(fixed)) != len(strings.Fields(l.S("text"))) {
				times = ""
			}
			if _, err := t.Exec("UPDATE lines SET text=?,times=? WHERE id=?", fixed, times, l.I("id")); err != nil {
				return err
			}
		}
		touch(t, id)
		return nil
	})
	return n, err
}
