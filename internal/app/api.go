package app

import (
	"errors"
	"fmt"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// shown picks the fields of a recording that the API returns.
func shown(r Row) Row {
	return Row{"id": r.I("id"), "title": r.S("title"), "kind": r.S("kind"), "source": r.S("source"), "held_on": r.S("held_on"), "place": r.S("place"), "consent": r.S("consent"), "consent_note": r.S("consent_note"), "language": r.S("lang"), "duration_ms": r.I("ms"), "bytes": r.I("bytes"), "has_sound": r.S("file") != "", "damaged": r.B("damaged"), "transcript": r.S("state"), "problem": r.S("problem"), "timed": r.B("timed"), "mine": r.B("mine"), "created_at": r.I("created_at")}
}

func (s *service) apiRoutes() {
	a := s.a
	// the kit answers unknown errors with 500, so "forbidden" becomes a clear 403 here
	api := func(pattern, min string, h platform.Handler) {
		a.API(pattern, min, func(c *platform.Ctx) error {
			err := h(c)
			if errors.Is(err, platform.ErrForbidden) {
				return c.JSON(403, Row{"error": "this recording is shared with you for reading only"})
			}
			return err
		})
	}
	api("GET /api/v1/recordings", "viewer", func(c *platform.Ctx) error {
		page := max(1, Row{"n": c.F("page")}.I("n"))
		rs, total, err := s.list(c, 50, page)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			x := shown(r)
			x["tags"] = r["tag_list"]
			out = append(out, x)
		}
		return c.JSON(200, Row{"data": out, "total": total, "page": page})
	})
	api("POST /api/v1/recordings", "editor", func(c *platform.Ctx) error {
		get := value(c)
		id, err := s.write(c, get, get("transcript"))
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"id": id})
	})
	api("GET /api/v1/recordings/{id}", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		x, p := shown(r), s.progress(r)
		x["pieces"], x["pieces_done"], x["pieces_failed"] = p["pieces"], p["done"], p["failed"]
		return c.JSON(200, x)
	})
	api("DELETE /api/v1/recordings/{id}", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), owns)
		if err != nil {
			return err
		}
		if err := s.destroy(r.I("id")); err != nil {
			return err
		}
		go s.settle()
		c.Audit("recording.delete", r.S("id"))
		c.W.WriteHeader(204)
		return nil
	})
	api("GET /api/v1/recordings/{id}/audio", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		return s.serve(c, r)
	})
	api("GET /api/v1/recordings/{id}/transcript", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		if f := c.F("format"); f != "" && f != "json" {
			return s.sendTranscript(c, r, f)
		}
		ls, err := s.lines(r.I("id"))
		if err != nil {
			return err
		}
		out := []Row{}
		for _, l := range ls {
			out = append(out, Row{"id": l.I("id"), "start_ms": l.I("start_ms"), "end_ms": l.I("end_ms"), "speaker": l.S("speaker"), "text": l.S("text")})
		}
		return c.JSON(200, Row{"state": r.S("state"), "timed": r.B("timed"), "lines": out})
	})
	api("PUT /api/v1/recordings/{id}/transcript", "editor", func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		get := value(c)
		n, err := s.replace(r, get("transcript"), get("replace") == "1")
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"lines": n})
	})
	api("POST /api/v1/recordings/{id}/transcribe", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		get := value(c)
		if r.S("state") == "failed" && get("resume") == "1" {
			err = s.resume(c.WS, r)
		} else {
			err = s.start(c.WS, r, get("replace") == "1")
		}
		if err != nil {
			return err
		}
		return c.JSON(202, Row{"transcript": "running"})
	})
	api("GET /api/v1/recordings/{id}/notes", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		rs, err := a.DB.All("SELECT id,title,kind,state,created_at,updated_at FROM notes WHERE recording_id=? ORDER BY id", r.I("id"))
		if err != nil {
			return err
		}
		return c.JSON(200, Row{"data": rs})
	})
	api("POST /api/v1/recordings/{id}/notes", "editor", func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		get := value(c)
		id, err := s.createNote(c, r, Row{"n": get("template")}.I("n"), get("how"))
		if err != nil {
			return err
		}
		return c.JSON(201, Row{"id": id})
	})
	api("GET /api/v1/notes/{id}", "viewer", func(c *platform.Ctx) error {
		n, r, err := s.note(c, reads)
		if err != nil {
			return err
		}
		ss, err := s.sections(n.I("id"))
		if err != nil {
			return err
		}
		if c.F("format") == "md" {
			c.W.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, err = fmt.Fprint(c.W, noteText(n, r, ss))
			return err
		}
		out := []Row{}
		for _, x := range ss {
			is := []Row{}
			for _, i := range x["items"].([]Row) {
				is = append(is, Row{"id": i.I("id"), "text": i.S("text"), "at_ms": i.I("at_ms"), "line": i.I("line_id"), "made_by": i.S("made_by")})
			}
			out = append(out, Row{"title": x.S("title"), "hint": x.S("hint"), "lines": is})
		}
		return c.JSON(200, Row{"id": n.I("id"), "recording": r.I("id"), "title": n.S("title"), "kind": n.S("kind"), "state": n.S("state"), "problem": n.S("problem"), "headings": out})
	})
	api("GET /api/v1/search", "viewer", func(c *platform.Ctx) error {
		rs, err := s.search(c, c.F("q"), 60)
		if err != nil {
			return err
		}
		out := []Row{}
		for _, r := range rs {
			t := ""
			for _, p := range r["parts"].([]Row) {
				t += p.S("t")
			}
			out = append(out, Row{"recording": r.I("id"), "title": r.S("title"), "found_in": r.S("sort"), "text": t, "address": r.S("href")})
		}
		return c.JSON(200, Row{"data": out})
	})
	api("POST /api/v1/uploads", "editor", s.openUpload)
	api("GET /api/v1/uploads/{id}", "editor", s.stateUpload)
	api("PUT /api/v1/uploads/{id}", "editor", s.fillUpload)
	api("POST /api/v1/uploads/{id}/finish", "editor", s.finishUpload)
}
