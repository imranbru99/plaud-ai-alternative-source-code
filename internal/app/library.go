package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/media"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

func (s *service) folders(c *platform.Ctx) []Row {
	rs, _ := s.a.DB.All("SELECT f.*,(SELECT COUNT(*) FROM recordings r WHERE r.folder_id=f.id) AS n FROM folders f WHERE f.workspace_id=? AND f.user_id=? ORDER BY f.name COLLATE NOCASE", c.WSID(), c.UID())
	return rs
}

func likeText(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
}

// find lists recordings the person may open.
func (s *service) list(c *platform.Ctx, size, page int64) ([]Row, int64, error) {
	where, args := seen, seenBy(c)
	add := func(q string, v ...any) { where += " AND " + q; args = append(args, v...) }
	if q := c.F("q"); q != "" {
		add(`r.title LIKE ? ESCAPE '\'`, likeText(q))
	}
	if t := c.F("tag"); t != "" {
		add("EXISTS(SELECT 1 FROM tags t WHERE t.recording_id=r.id AND t.name=?)", t)
	}
	if k := c.F("kind"); k != "" {
		add("r.kind=?", k)
	}
	if f := (Row{"n": c.F("folder")}).I("n"); f > 0 {
		add("r.folder_id=? AND r.user_id=?", f, c.UID())
	}
	switch c.F("who") {
	case "me":
		add("r.user_id=?", c.UID())
	case "others":
		add("r.user_id<>?", c.UID())
	}
	total := s.a.DB.Int("SELECT COUNT(*) FROM recordings r WHERE "+where, args...)
	rs, err := s.a.DB.All("SELECT "+recCols+",u.name AS person,(SELECT COUNT(*) FROM lines l WHERE l.recording_id=r.id) AS n_lines,(SELECT COUNT(*) FROM notes n WHERE n.recording_id=r.id) AS n_notes,(SELECT COUNT(*) FROM grants g WHERE g.recording_id=r.id) AS n_grants,(SELECT group_concat(name) FROM tags t WHERE t.recording_id=r.id) AS tags FROM recordings r LEFT JOIN users u ON u.id=r.user_id WHERE "+where+" ORDER BY r.created_at DESC,r.id DESC LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	for _, r := range rs {
		r["mine"], r["length"], r["tag_list"] = r.I("user_id") == c.UID(), length(r), splitList(r.S("tags"))
	}
	return rs, total, err
}

func length(r Row) string {
	if r.I("ms") == 0 {
		return ""
	}
	return Clock(r.I("ms"))
}

func (s *service) dashboard(c *platform.Ctx) (string, Row, error) {
	recent, total, err := s.list(c, 6, 1)
	if err != nil {
		return "", nil, err
	}
	day := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02")
	db := s.a.DB
	work, _ := db.All("SELECT "+recCols+",(SELECT COUNT(*) FROM pieces p WHERE p.recording_id=r.id) AS total,(SELECT COUNT(*) FROM pieces p WHERE p.recording_id=r.id AND p.state='done') AS ready FROM recordings r WHERE r.workspace_id=? AND r.user_id=? AND r.state IN('running','failed') ORDER BY r.id DESC LIMIT 5", c.WSID(), c.UID())
	leaving, _ := db.All("SELECT r.id,r.title,r.delete_on FROM recordings r WHERE r.workspace_id=? AND r.user_id=? AND r.delete_on<>'' AND r.delete_on<=? ORDER BY r.delete_on LIMIT 5", c.WSID(), c.UID(), day)
	notes, _ := db.All("SELECT n.id,n.title,n.updated_at,r.title AS recording FROM notes n JOIN recordings r ON r.id=n.recording_id WHERE "+seen+" ORDER BY n.updated_at DESC,n.id DESC LIMIT 5", seenBy(c)...)
	lim := s.a.PlanOf(c.WS).Limits
	used := s.used(c.WSID())
	return "dash", Row{"Title": "Overview", "Recent": recent, "Total": total, "Work": work, "Leaving": leaving, "Notes": notes,
		"Open":  db.Int("SELECT COUNT(*) FROM uploads WHERE user_id=? AND workspace_id=? AND state='open'", c.UID(), c.WSID()),
		"Links": db.Int("SELECT COUNT(*) FROM shares WHERE workspace_id=? AND user_id=? AND withdrawn_at=0 AND expires_at>?", c.WSID(), c.UID(), platform.Now()),
		"Used":  bytesText(used), "UsedMB": used / 1000000, "Space": lim["storage"], "Minutes": s.a.Used(c.WSID(), "minutes"), "MinutesMax": lim["minutes"], "Speech": s.connection(c.WS).ready()}, nil
}

func (s *service) libraryRoutes() {
	a := s.a
	a.Member("GET /app/recordings", "viewer", func(c *platform.Ctx) error {
		page := max(1, Row{"n": c.F("page")}.I("n"))
		rs, total, err := s.list(c, 40, page)
		if err != nil {
			return err
		}
		tags, _ := a.DB.All("SELECT t.name,COUNT(*) AS n FROM tags t JOIN recordings r ON r.id=t.recording_id WHERE "+seen+" GROUP BY t.name ORDER BY n DESC,t.name LIMIT 30", seenBy(c)...)
		return c.Render("library", Row{"Title": "Recordings", "Rows": rs, "Total": total, "Folders": s.folders(c), "Tags": tags, "Kinds": Kinds, "Q": c.F("q"), "Tag": c.F("tag"), "Kind": c.F("kind"), "Who": c.F("who"), "Folder": Row{"n": c.F("folder")}.I("n"), "Page": page, "Prev": page - 1, "Next": page + 1, "More": total > page*40})
	})
	a.Member("GET /app/recordings/{id}", "viewer", s.page)
	a.Member("POST /app/recordings/{id}", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		get := c.F
		if !r.B("mine") { // folder and consent belong to the person who recorded
			get = func(k string) string {
				if k == "folder_id" {
					return ""
				}
				if k == "consent" || k == "consent_note" {
					return r.S(k)
				}
				return c.F(k)
			}
		}
		d, err := s.details(c, get)
		if err != nil {
			return err
		}
		if d.S("title") == "" {
			return platform.UserError("Give the recording a title.")
		}
		folder := d.I("folder_id")
		if !r.B("mine") {
			folder = r.I("folder_id")
		}
		err = s.tx(func(t *sql.Tx) error {
			if _, err := t.Exec("UPDATE recordings SET title=?,kind=?,held_on=?,place=?,consent=?,consent_note=?,folder_id=?,lang=?,updated_at=? WHERE id=?", d.S("title"), d.S("kind"), d.S("held_on"), d.S("place"), d.S("consent"), d.S("consent_note"), folder, d.S("lang"), platform.Now(), r.I("id")); err != nil {
				return err
			}
			return setTags(t, r.I("id"), d.S("tags"))
		})
		if err != nil {
			return err
		}
		return c.Go(at(r)+"?tab=details", "Saved.")
	})
	a.Member("GET /app/recordings/{id}/audio", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		return s.serve(c, r)
	})
	a.Member("GET /app/recordings/{id}/peaks", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		return s.servePeaks(c, r.I("id"))
	})
	a.Member("POST /app/recordings/{id}/peaks", "editor", answers(func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(c.R.Body, 1<<20))
		if want := r.I("ms") / 100; err != nil || r.S("file") == "" || int64(len(b)) < want*9/10-20 || int64(len(b)) > want+100 {
			return platform.UserError("The waveform does not fit the recording.")
		}
		_, err = a.DB.Run("UPDATE recordings SET peaks=? WHERE id=? AND peaks IS NULL", b, r.I("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"ok": true})
	}))
	a.Member("GET /app/recordings/{id}/piece/{n}", "viewer", s.piece)
	a.Member("GET /app/recordings/{id}/export/{format}", "viewer", s.export)
	a.Member("POST /app/recordings/{id}/people", "viewer", s.people)
	a.Member("POST /app/recordings/{id}/sound/delete", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), owns)
		if err != nil {
			return err
		}
		if err := s.silence(r.I("id")); err != nil {
			return err
		}
		c.Audit("recording.sound.delete", r.S("id"))
		return c.Go(at(r), "The sound was deleted. The text stays.")
	})
	a.Member("POST /app/recordings/{id}/delete", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), owns)
		if err != nil {
			return err
		}
		if err := s.destroy(r.I("id")); err != nil {
			return err
		}
		go s.settle()
		c.Audit("recording.delete", r.S("id"))
		return done(c, "/app/recordings", "The recording was deleted with its sound, transcript, notes and links.")
	})
	a.Member("POST /app/folders", "editor", func(c *platform.Ctx) error {
		n := name(c.F("name"))
		if n == "" {
			return platform.UserError("Name the folder.")
		}
		if a.DB.Int("SELECT COUNT(*) FROM folders WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID()) >= 200 {
			return platform.UserError("You have 200 folders already.")
		}
		id, err := a.DB.Insert("folders", Row{"workspace_id": c.WSID(), "user_id": c.UID(), "name": n, "created_at": platform.Now()})
		if err != nil {
			return err
		}
		return c.Go(fmt.Sprintf("/app/recordings?folder=%d", id), "Folder created.")
	})
	a.Member("POST /app/folders/{id}", "viewer", func(c *platform.Ctx) error {
		f, err := a.DB.One("SELECT * FROM folders WHERE id=? AND workspace_id=? AND user_id=?", c.ID("id"), c.WSID(), c.UID())
		if err != nil {
			return err
		}
		if f == nil {
			return platform.ErrNotFound
		}
		if c.F("do") == "delete" {
			if err := s.tx(func(t *sql.Tx) error {
				if _, err := t.Exec("UPDATE recordings SET folder_id=0 WHERE folder_id=?", f.I("id")); err != nil {
					return err
				}
				_, err := t.Exec("DELETE FROM folders WHERE id=?", f.I("id"))
				return err
			}); err != nil {
				return err
			}
			return c.Go("/app/recordings", "Folder removed. Its recordings are still here.")
		}
		n := name(c.F("name"))
		if n == "" {
			return platform.UserError("Name the folder.")
		}
		if _, err := a.DB.Run("UPDATE folders SET name=? WHERE id=?", n, f.I("id")); err != nil {
			return err
		}
		return c.Go("/app/recordings?folder="+f.S("id"), "Folder renamed.")
	})
	a.Member("GET /app/search", "viewer", func(c *platform.Ctx) error {
		q := c.F("q")
		rs, err := s.search(c, q, 60)
		if err != nil {
			return err
		}
		return c.Render("search", Row{"Title": "Search", "Q": q, "Rows": rs})
	})
}

func at(r Row) string { return "/app/recordings/" + r.S("id") }

// page shows a recording with its player, transcript, marks and notes.
func (s *service) page(c *platform.Ctx) error {
	r, err := s.recording(c, c.ID("id"), reads)
	if err != nil {
		return err
	}
	id, db := r.I("id"), s.a.DB
	ls, err := s.lines(id)
	if err != nil {
		return err
	}
	who := voices(ls)
	marks, _ := db.All("SELECT * FROM marks WHERE recording_id=? ORDER BY at_ms,id", id)
	for _, m := range marks {
		m["clock"] = Clock(m.I("at_ms"))
	}
	notes, _ := db.All("SELECT n.*,(SELECT COUNT(*) FROM items i JOIN sections x ON x.id=i.section_id WHERE x.note_id=n.id) AS n_items FROM notes n WHERE recording_id=? ORDER BY id", id)
	pieces, _ := db.All("SELECT n,from_ms,to_ms,state,problem FROM pieces WHERE recording_id=? ORDER BY n", id)
	ready, broken := 0, 0
	for _, p := range pieces {
		p["from"], p["to"] = Clock(p.I("from_ms")), Clock(p.I("to_ms"))
		switch p.S("state") {
		case "done":
			ready++
		case "failed":
			broken++
		}
	}
	tags, _ := db.One("SELECT group_concat(name,', ') AS t FROM tags WHERE recording_id=?", id)
	d := Row{"Title": r.S("title"), "R": r, "Lines": ls, "Who": who, "Marks": marks, "Notes": notes, "Pieces": pieces, "Ready": ready, "Broken": broken, "Tags": tags.S("t"), "Length": length(r), "Size": bytesText(r.I("bytes")),
		"Tab": c.F("tab"), "Kinds": Kinds, "Consents": Consents, "Speech": s.connection(c.WS).ready(), "SpeechOwn": s.connection(c.WS).own, "Model": s.model(c.WS).Ready(), "Busy": r.S("state") == "running",
		"Templates": s.templates(c), "Data": Row{"id": id, "ms": r.I("ms"), "sound": r.S("file") != "", "peaks": r.B("has_peaks"), "base": at(r), "edit": r.B("may_edit"), "marks": marks, "timed": r.B("timed"), "running": r.S("state") == "running"}}
	if r.B("mine") {
		d["Folders"] = s.folders(c)
		d["Members"], _ = db.All("SELECT u.id,u.name,m.role,g.user_id IS NOT NULL AS has,COALESCE(g.edits,0) AS edits FROM members m JOIN users u ON u.id=m.user_id LEFT JOIN grants g ON g.user_id=u.id AND g.recording_id=? WHERE m.workspace_id=? AND u.id<>? ORDER BY u.name", id, c.WSID(), c.UID())
		d["Everybody"], _ = db.One("SELECT edits FROM grants WHERE recording_id=? AND user_id=0", id)
		d["Shares"] = s.shares(c, "s.recording_id=?", id)
	}
	hue := []int{}
	for i := range who {
		hue = append(hue, i%6)
	}
	d["Fate"], d["Hues"] = s.fate(r), hue
	return c.Render("recording", d)
}

// voices gives every line its clock time and the colour of its speaker, and returns the speakers.
func voices(ls []Row) []string {
	who := []string{}
	for _, l := range ls {
		i := slices.Index(who, l.S("speaker"))
		if i < 0 && l.S("speaker") != "" {
			i, who = len(who), append(who, l.S("speaker"))
		}
		l["hue"], l["clock"] = i%6, Clock(l.I("start_ms"))
	}
	return who
}

func (s *service) lines(id int64) ([]Row, error) {
	return s.a.DB.All("SELECT id,start_ms,end_ms,speaker,text,times,edited FROM lines WHERE recording_id=? ORDER BY start_ms,pos,id", id)
}

// serve sends the sound. Players ask for many ranges, and the permission is checked for each request.
func (s *service) serve(c *platform.Ctx, r Row) error {
	if r.S("file") == "" {
		return platform.ErrNotFound
	}
	f, err := s.media.Open(r.S("file"))
	if err != nil {
		slog.Error("a sound file is missing", "recording", r.I("id"), "err", err)
		return platform.ErrNotFound
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	h := c.W.Header()
	h.Set("Content-Type", r.S("type"))
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": fileName(r.S("title"), extension(r.S("type")))}))
	http.ServeContent(c.W, c.R, "", st.ModTime(), f)
	return nil
}

func extension(t string) string {
	return map[string]string{"audio/wav": "wav", "audio/mpeg": "mp3", "audio/mp4": "m4a", "audio/ogg": "ogg", "audio/webm": "webm"}[t]
}

func fileName(title, ext string) string {
	t := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '-'
		}
		return r
	}, platform.Trunc(80, title))
	return strings.Trim(t, ". ") + "." + ext
}

func (s *service) servePeaks(c *platform.Ctx, id int64) error {
	p, err := s.a.DB.One("SELECT peaks FROM recordings WHERE id=?", id)
	if err != nil || p.S("peaks") == "" {
		return platform.ErrNotFound
	}
	c.W.Header().Set("Content-Type", "application/octet-stream")
	c.W.Header().Set("Cache-Control", "private, no-store")
	_, err = io.WriteString(c.W, p.S("peaks"))
	return err
}

// stretch is the length of a piece that a browser reads to draw the waveform.
const stretch = 5 * 60 * 1000

func (s *service) piece(c *platform.Ctx) error {
	r, err := s.recording(c, c.ID("id"), reads)
	if err != nil {
		return err
	}
	n := c.ID("n")
	if r.S("file") == "" || n < 0 || n*stretch >= r.I("ms") {
		return platform.ErrNotFound
	}
	s.reading <- struct{}{}
	defer func() { <-s.reading }()
	f, err := s.media.Open(r.S("file"))
	if err != nil {
		return platform.ErrNotFound
	}
	defer f.Close()
	m, err := media.Open(f, r.I("bytes"))
	if err != nil {
		return err
	}
	c.W.Header().Set("Content-Type", m.Type)
	c.W.Header().Set("Cache-Control", "private, no-store")
	if _, err = m.Cut(c.W, n*stretch, (n+1)*stretch); err == media.ErrEmpty {
		return platform.ErrNotFound
	}
	return nil // the head is out already, so a problem can only end the answer
}

func (s *service) export(c *platform.Ctx) error {
	r, err := s.recording(c, c.ID("id"), reads)
	if err != nil {
		return err
	}
	return s.sendTranscript(c, r, c.R.PathValue("format"))
}

func (s *service) sendTranscript(c *platform.Ctx, r Row, format string) error {
	types := map[string]string{"srt": "application/x-subrip", "vtt": "text/vtt", "txt": "text/plain"}
	if types[format] == "" {
		return platform.ErrNotFound
	}
	rows, err := s.lines(r.I("id"))
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return platform.UserError("There is no transcript to export yet.")
	}
	if !r.B("timed") && format != "txt" {
		return platform.UserError("This transcript has no times, so it can only be exported as text.")
	}
	ls := []Line{}
	for _, l := range rows {
		ls = append(ls, Line{Start: l.I("start_ms"), End: l.I("end_ms"), Who: l.S("speaker"), Text: l.S("text")})
	}
	c.W.Header().Set("Content-Type", types[format]+"; charset=utf-8")
	c.W.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": fileName(r.S("title"), format)}))
	_, err = io.WriteString(c.W, Export(ls, format, r.B("timed")))
	return err
}

// people sets who in the workspace may open a recording.
func (s *service) people(c *platform.Ctx) error {
	r, err := s.recording(c, c.ID("id"), owns)
	if err != nil {
		return err
	}
	id := r.I("id")
	ms, err := s.a.DB.All("SELECT user_id FROM members WHERE workspace_id=? AND user_id<>?", c.WSID(), c.UID())
	if err != nil {
		return err
	}
	had, _ := s.a.DB.All("SELECT user_id FROM grants WHERE recording_id=?", id)
	fresh := []int64{}
	err = s.tx(func(t *sql.Tx) error {
		if _, err := t.Exec("DELETE FROM grants WHERE recording_id=?", id); err != nil {
			return err
		}
		give := func(user int64, how string) error {
			if how != "read" && how != "edit" {
				return nil
			}
			if user > 0 && !slices.ContainsFunc(had, func(h Row) bool { return h.I("user_id") == user }) {
				fresh = append(fresh, user)
			}
			_, err := t.Exec("INSERT INTO grants(recording_id,user_id,edits) VALUES(?,?,?)", id, user, how == "edit")
			return err
		}
		if err := give(0, c.F("all")); err != nil {
			return err
		}
		for _, m := range ms {
			if err := give(m.I("user_id"), c.F("p"+m.S("user_id"))); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, u := range fresh {
		s.a.Notify(u, c.User.S("name")+" shared a recording with you", at(r))
	}
	c.Audit("recording.people", r.S("id"))
	return c.Go(at(r)+"?tab=sharing", "Saved.")
}

// halt stops a transcription that is running.
func (s *service) halt(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.stop[id] {
		f()
	}
	delete(s.stop, id)
}

// silence deletes the sound of a recording and keeps the text.
func (s *service) silence(id int64) error {
	s.halt(id)
	r, err := s.a.DB.One("SELECT file,state FROM recordings WHERE id=?", id)
	if err != nil || r == nil {
		return err
	}
	err = s.tx(func(t *sql.Tx) error {
		if _, err := t.Exec("UPDATE recordings SET file='',bytes=0,peaks=NULL,run='',sound_deleted_at=?,state=CASE WHEN state='done' THEN 'done' ELSE 'none' END,problem='' WHERE id=?", platform.Now(), id); err != nil {
			return err
		}
		if _, err := t.Exec("UPDATE shares SET sound=0 WHERE recording_id=?", id); err != nil {
			return err
		}
		_, err := t.Exec("DELETE FROM pieces WHERE recording_id=?", id)
		return err
	})
	if err == nil {
		s.erase(r.S("file"))
	}
	return err
}

// destroy deletes a recording with its sound, pieces, transcript, marks, notes, links, search entries and messages about it.
func (s *service) destroy(id int64) error {
	s.halt(id)
	r, err := s.a.DB.One("SELECT file FROM recordings WHERE id=?", id)
	if err != nil || r == nil {
		return err
	}
	href := fmt.Sprintf("/app/recordings/%d", id)
	err = s.tx(func(t *sql.Tx) error {
		for _, q := range []string{"DELETE FROM notifications WHERE href=?1 OR href LIKE ?1||'?%' OR href IN(SELECT '/app/notes/'||id FROM notes WHERE recording_id=?2)", "DELETE FROM uploads WHERE recording_id=?2 AND ?1<>''", "DELETE FROM recordings WHERE id=?2 AND ?1<>''"} {
			if _, err := t.Exec(q, href, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.erase(r.S("file"))
	}
	return err
}

// settle moves the log of the database into its file, so that deleted text does not wait there.
func (s *service) settle() {
	for range 20 { // somebody may be reading an older state at this moment
		r, err := s.a.DB.One("PRAGMA wal_checkpoint(TRUNCATE)")
		if err == nil && r.I("busy") == 0 {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	slog.Warn("the database log was not emptied yet")
}

// search looks through transcripts, marks, notes and titles of the recordings a person may open.
func (s *service) search(c *platform.Ctx, q string, n int64) ([]Row, error) {
	ws := plain(q)
	if len(ws) == 0 {
		return []Row{}, nil
	}
	terms := []string{}
	for _, w := range ws[:min(len(ws), 12)] {
		terms = append(terms, `"`+strings.ReplaceAll(w, `"`, "")+`"`)
	}
	terms[len(terms)-1] += "*"
	x, cancel := context.WithTimeout(c.R.Context(), 10*time.Second)
	defer cancel()
	rows, err := s.a.DB.QueryContext(x, `SELECT f.rowid%4 AS k, r.id, r.title, COALESCE(l.start_ms,m.at_ms,i.at_ms,-1), COALESCE(l.id,0), COALESCE(l.speaker,''), COALESCE(sc.note_id,0), snippet(find,0,char(2),char(3),'…',24)
FROM find f
LEFT JOIN lines l ON f.rowid%4=0 AND l.id=f.rowid/4
LEFT JOIN marks m ON f.rowid%4=1 AND m.id=f.rowid/4
LEFT JOIN items i ON f.rowid%4=2 AND i.id=f.rowid/4
LEFT JOIN sections sc ON sc.id=i.section_id
JOIN recordings r ON r.id=COALESCE(l.recording_id,m.recording_id,i.recording_id,CASE WHEN f.rowid%4=3 THEN f.rowid/4 END)
WHERE find MATCH ? AND `+seen+` ORDER BY r.created_at DESC,r.id DESC,4 LIMIT ?`, append(append([]any{strings.Join(terms, " ")}, seenBy(c)...), n)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		var k, id, ms, line, note int64
		var title, who, text string
		if err := rows.Scan(&k, &id, &title, &ms, &line, &who, &note, &text); err != nil {
			return nil, err
		}
		href := "/app/recordings/" + strconv.FormatInt(id, 10)
		switch {
		case note > 0:
			href = "/app/notes/" + strconv.FormatInt(note, 10)
		case line > 0:
			href += "?t=" + strconv.FormatInt(ms, 10) + "#l" + strconv.FormatInt(line, 10)
		case ms >= 0:
			href += "?t=" + strconv.FormatInt(ms, 10)
		}
		parts := []Row{}
		for i, p := range strings.Split(text, "\x02") {
			hit, rest, ok := strings.Cut(p, "\x03")
			if i == 0 || !ok {
				parts = append(parts, Row{"t": p})
				continue
			}
			parts = append(parts, Row{"t": hit, "hit": true}, Row{"t": rest})
		}
		r := Row{"id": id, "title": title, "href": href, "speaker": who, "parts": parts, "sort": []string{"Transcript", "Mark", "Note", "Title"}[k]}
		if ms >= 0 && note == 0 {
			r["clock"] = Clock(ms)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
