package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/media"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// maxFile is the largest recording in bytes.
const maxFile = 1 << 30

func (s *service) uploadRoutes() {
	a := s.a
	a.Member("GET /app/record", "editor", func(c *platform.Ctx) error {
		open, err := a.DB.All("SELECT * FROM uploads WHERE user_id=? AND workspace_id=? AND state='open' ORDER BY id DESC", c.UID(), c.WSID())
		if err != nil {
			return err
		}
		for _, u := range open {
			u["got_text"], u["live"] = bytesText(u.I("got")), u.I("size") == 0
			if u.I("size") > 0 {
				u["part"] = u.I("got") * 100 / u.I("size")
			}
		}
		tab := c.F("tab")
		if tab != "upload" && tab != "write" {
			tab = "record"
		}
		return c.Render("record", Row{"Title": "Add a recording", "Kinds": Kinds, "Consents": Consents, "Folders": s.folders(c), "Open": open, "Tab": tab, "Fresh": Row{"kind": "other", "held_on": time.Now().UTC().Format("2006-01-02")}})
	})
	a.Member("POST /app/uploads", "editor", answers(s.openUpload))
	a.Member("GET /app/uploads/{id}", "editor", answers(s.stateUpload))
	a.Member("PUT /app/uploads/{id}", "editor", answers(s.fillUpload))
	a.Member("POST /app/uploads/{id}/finish", "editor", answers(s.finishUpload))
	a.Member("POST /app/uploads/{id}/cancel", "viewer", func(c *platform.Ctx) error {
		u, err := s.upload(c)
		if err != nil {
			return err
		}
		if u.S("state") == "open" {
			if !s.busy.try(u.I("id")) {
				return platform.UserError("This upload is still receiving data. Stop it first.")
			}
			defer s.busy.free(u.I("id"))
			if _, err := a.DB.Run("DELETE FROM uploads WHERE id=? AND state='open'", u.I("id")); err != nil {
				return err
			}
			if a.DB.Int("SELECT COUNT(*) FROM uploads WHERE id=?", u.I("id")) == 0 {
				s.erase(u.S("file"))
			}
		}
		return done(c, "/app/record", "Upload discarded.")
	})
}

func (s *service) upload(c *platform.Ctx) (Row, error) {
	u, err := s.a.DB.One("SELECT * FROM uploads WHERE id=? AND workspace_id=? AND user_id=?", c.ID("id"), c.WSID(), c.UID())
	if err == nil && u == nil {
		err = platform.ErrNotFound
	}
	return u, err
}

// used counts the bytes of a workspace, including what open uploads have announced.
func (s *service) used(ws int64) int64 {
	return s.a.DB.Int("SELECT (SELECT COALESCE(SUM(bytes),0) FROM recordings WHERE workspace_id=?1)+(SELECT COALESCE(SUM(MAX(size,got)),0) FROM uploads WHERE workspace_id=?1 AND state='open')", ws)
}

func (s *service) limit(ws Row) int64 {
	n := s.a.PlanOf(ws).Limits["storage"]
	if n < 0 {
		return -1
	}
	return n * 1000000
}

var errFull = platform.UserError("There is not enough space left in your plan. Delete recordings or move to a larger plan.")

// value reads a field from a form or a JSON body.
func value(c *platform.Ctx) func(string) string {
	if strings.HasPrefix(c.R.Header.Get("Content-Type"), "application/json") {
		var in map[string]any
		_ = json.NewDecoder(c.R.Body).Decode(&in)
		return func(k string) string {
			switch v := in[k].(type) {
			case bool:
				return map[bool]string{true: "1", false: ""}[v]
			case []any, map[string]any:
				return toJSON(v)
			}
			return strings.TrimSpace(Row{"v": in[k]}.S("v"))
		}
	}
	return c.F
}

// details checks what a person says about a recording.
func (s *service) details(c *platform.Ctx, get func(string) string) (Row, error) {
	d := Row{"title": platform.Trunc(200, clean(get("title"))), "kind": get("kind"), "held_on": get("held_on"), "place": platform.Trunc(200, clean(get("place"))), "consent": get("consent"), "consent_note": platform.Trunc(1000, get("consent_note")), "folder_id": Row{"n": get("folder_id")}.I("n"), "tags": strings.Join(tagList(get("tags")), ","), "lang": strings.ToLower(get("lang"))}
	if d.S("kind") == "" {
		d["kind"] = "other"
	}
	if !slices.Contains(Kinds, d.S("kind")) {
		return nil, platform.UserError("Choose an occasion from the list.")
	}
	if d.S("held_on") != "" && !validDay(d.S("held_on")) {
		return nil, platform.UserError("The day is not a valid date.")
	}
	if !slices.Contains(Consents, d.S("consent")) {
		return nil, platform.UserError("Say how the people on the recording agreed to it.")
	}
	if l := d.S("lang"); l != "" && (len(l) != 2 || l[0] < 'a' || l[0] > 'z' || l[1] < 'a' || l[1] > 'z') {
		return nil, platform.UserError("Write the language as two letters, such as en or bn.")
	}
	if f := d.I("folder_id"); f > 0 && s.a.DB.Int("SELECT COUNT(*) FROM folders WHERE id=? AND workspace_id=? AND user_id=?", f, c.WSID(), c.UID()) == 0 {
		return nil, platform.UserError("This folder does not exist.")
	}
	return d, nil
}

func tagList(s string) []string {
	out := []string{}
	for _, t := range splitList(s) {
		t = platform.Trunc(40, strings.ToLower(clean(strings.TrimLeft(t, "#"))))
		if t != "" && !slices.Contains(out, t) && len(out) < 12 {
			out = append(out, t)
		}
	}
	return out
}

func (s *service) openUpload(c *platform.Ctx) error {
	get := value(c)
	d, err := s.details(c, get)
	if err != nil {
		return err
	}
	size, err := strconv.ParseInt(get("size"), 10, 64)
	if err != nil || size < 0 {
		return platform.UserError("Send the size of the file in bytes, or 0 for a recording that is still running.")
	}
	if size > maxFile {
		return platform.UserError("The file is larger than 1 GB.")
	}
	file := platform.Trunc(200, clean(filepath.Base(strings.ReplaceAll(get("name"), `\`, "/"))))
	if d.S("title") == "" {
		if d["title"] = strings.TrimSuffix(file, filepath.Ext(file)); d.S("title") == "" || file == "." {
			d["title"] = "Recording"
		}
	}
	d["source"] = "upload"
	if size == 0 {
		d["source"] = "browser"
	}
	s.space.Lock()
	defer s.space.Unlock()
	if s.a.DB.Int("SELECT COUNT(*) FROM uploads WHERE user_id=? AND state='open'", c.UID()) >= 20 {
		return platform.UserError("You have 20 unfinished uploads. Finish or discard some first.")
	}
	if lim := s.limit(c.WS); lim >= 0 && s.used(c.WSID())+size > lim {
		return errFull
	}
	stored := platform.Token(16)
	f, err := s.media.OpenFile(stored, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_ = f.Close()
	id, err := s.a.DB.Insert("uploads", Row{"workspace_id": c.WSID(), "user_id": c.UID(), "name": file, "size": size, "file": stored, "details": toJSON(d), "created_at": platform.Now(), "updated_at": platform.Now()})
	if err != nil {
		s.erase(stored)
		return err
	}
	return c.JSON(201, Row{"id": id, "got": 0, "part": 4 << 20})
}

func (s *service) stateUpload(c *platform.Ctx) error {
	u, err := s.upload(c)
	if err != nil {
		return err
	}
	return c.JSON(200, Row{"id": u.I("id"), "got": u.I("got"), "size": u.I("size"), "state": u.S("state"), "recording": u.I("recording_id")})
}

// fillUpload adds the next part. A part counts only when it arrived completely, so an interrupted one is sent again.
func (s *service) fillUpload(c *platform.Ctx) error {
	u, err := s.upload(c)
	if err != nil {
		return err
	}
	id := u.I("id")
	if !s.busy.try(id) {
		return c.JSON(409, Row{"error": "Another part is arriving.", "got": u.I("got")})
	}
	defer s.busy.free(id)
	if u, err = s.upload(c); err != nil { // the position may have moved meanwhile
		return err
	}
	if u.S("state") != "open" {
		return c.JSON(409, Row{"error": "This upload is finished.", "got": u.I("got")})
	}
	at, err := strconv.ParseInt(c.R.Header.Get("X-Offset"), 10, 64)
	if err != nil || at != u.I("got") {
		return c.JSON(409, Row{"error": "Continue at the given position.", "got": u.I("got")})
	}
	b, err := io.ReadAll(c.R.Body)
	if err != nil {
		return platform.UserError("The part did not arrive completely. Parts may have up to 6 MB.")
	}
	if len(b) == 0 {
		return platform.UserError("The part is empty.")
	}
	total := at + int64(len(b))
	if size := u.I("size"); size > 0 && total > size || total > maxFile {
		return platform.UserError("The file is larger than announced.")
	}
	if u.I("size") == 0 {
		s.space.Lock()
		defer s.space.Unlock()
		if lim := s.limit(c.WS); lim >= 0 && s.used(c.WSID())+int64(len(b)) > lim {
			return errFull
		}
	}
	f, err := s.media.OpenFile(u.S("file"), os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(b, at)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if _, err := s.a.DB.Run("UPDATE uploads SET got=?,updated_at=? WHERE id=?", total, platform.Now(), id); err != nil {
		return err
	}
	return c.JSON(200, Row{"got": total})
}

type markIn struct {
	At    int64  `json:"at_ms"`
	Label string `json:"label"`
}

func (s *service) finishUpload(c *platform.Ctx) error {
	u, err := s.upload(c)
	if err != nil {
		return err
	}
	id := u.I("id")
	if !s.busy.try(id) {
		return c.JSON(409, Row{"error": "The last part is still arriving.", "got": u.I("got")})
	}
	defer s.busy.free(id)
	if u, err = s.upload(c); err != nil {
		return err
	}
	if u.S("state") == "done" { // the answer to the first call was lost
		return c.JSON(200, Row{"recording": u.I("recording_id")})
	}
	if u.I("got") == 0 || u.I("got") < u.I("size") {
		return c.JSON(409, Row{"error": "Parts are missing.", "got": u.I("got")})
	}
	get := value(c)
	var marks []markIn
	if m := get("marks"); m != "" && json.Unmarshal([]byte(m), &marks) != nil {
		return platform.UserError("The marks could not be read.")
	}
	var d Row
	if err := json.Unmarshal([]byte(u.S("details")), &d); err != nil {
		return err
	}
	s.reading <- struct{}{}
	defer func() { <-s.reading }()
	info, err := s.examine(u.S("file"))
	if err != nil {
		if errors.Is(err, media.ErrType) || errors.Is(err, media.ErrBroken) || errors.Is(err, media.ErrLong) {
			_, _ = s.a.DB.Run("DELETE FROM uploads WHERE id=?", id)
			s.erase(u.S("file"))
			return platform.UserError("The file was not accepted: " + err.Error() + ".")
		}
		return err
	}
	now := platform.Now()
	rec := Row{"workspace_id": c.WSID(), "user_id": c.UID(), "file": info.file, "type": info.kind, "bytes": info.bytes, "ms": info.ms, "damaged": info.damaged, "created_at": now, "updated_at": now}
	if info.peaks != nil {
		rec["peaks"] = info.peaks
	}
	for _, k := range []string{"title", "kind", "held_on", "place", "consent", "consent_note", "lang", "source"} {
		rec[k] = d.S(k)
	}
	if f := d.I("folder_id"); s.a.DB.Int("SELECT COUNT(*) FROM folders WHERE id=? AND user_id=?", f, c.UID()) > 0 {
		rec["folder_id"] = f
	}
	var rid int64
	err = s.tx(func(t *sql.Tx) error {
		var err error
		if rid, err = insert(t, "recordings", rec); err != nil {
			return err
		}
		if err := setTags(t, rid, d.S("tags")); err != nil {
			return err
		}
		for _, m := range marks[:min(len(marks), 500)] {
			if m.At >= 0 && m.At <= info.ms+2000 {
				if _, err := insert(t, "marks", Row{"recording_id": rid, "at_ms": min(m.At, info.ms), "label": platform.Trunc(200, clean(m.Label))}); err != nil {
					return err
				}
			}
		}
		_, err = t.Exec("UPDATE uploads SET state='done',recording_id=?,details='{}',name='' WHERE id=?", rid, id)
		return err
	})
	if err != nil {
		if info.file != u.S("file") {
			s.erase(info.file)
		}
		return err
	}
	if info.file != u.S("file") {
		s.erase(u.S("file"))
	}
	c.Audit("recording.create", strconv.FormatInt(rid, 10))
	return c.JSON(201, Row{"recording": rid})
}

type examined struct {
	file, kind string
	bytes, ms  int64
	damaged    bool
	peaks      []byte
}

// examine checks a stored file and writes it again when a browser left out its length and index.
func (s *service) examine(file string) (examined, error) {
	f, err := s.media.Open(file)
	if err != nil {
		return examined{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return examined{}, err
	}
	m, err := media.Open(f, st.Size())
	if err != nil {
		return examined{}, err
	}
	out := examined{file: file, kind: m.Type, bytes: st.Size(), ms: m.Ms, damaged: m.Damaged, peaks: m.Peaks()}
	if !m.Rewrite {
		return out, nil
	}
	fresh := platform.Token(16)
	w, err := s.media.OpenFile(fresh, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return out, nil
	}
	_, err = m.Cut(w, 0, media.MaxMs*2)
	if e := w.Close(); err == nil {
		err = e
	}
	st, e := s.media.Stat(fresh)
	if err != nil || e != nil {
		slog.Warn("the recording keeps its first form", "err", err)
		s.erase(fresh)
		return out, nil
	}
	out.file, out.bytes = fresh, st.Size()
	return out, nil
}

// erase removes a stored file. What cannot be removed now is found again by the sweep.
func (s *service) erase(file string) {
	if file == "" {
		return
	}
	if err := s.media.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("a stored file could not be removed", "err", err)
	}
}

func insert(t *sql.Tx, table string, r Row) (int64, error) {
	cols, marks, args := []string{}, []string{}, []any{}
	for k, v := range r {
		cols, marks, args = append(cols, k), append(marks, "?"), append(args, v)
	}
	res, err := t.Exec("INSERT INTO "+table+"("+strings.Join(cols, ",")+") VALUES("+strings.Join(marks, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func setTags(t *sql.Tx, id int64, tags string) error {
	if _, err := t.Exec("DELETE FROM tags WHERE recording_id=?", id); err != nil {
		return err
	}
	for _, v := range tagList(tags) {
		if _, err := t.Exec("INSERT INTO tags(recording_id,name) VALUES(?,?)", id, v); err != nil {
			return err
		}
	}
	return nil
}
