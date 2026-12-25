package app

import (
	"database/sql"
	"log/slog"
	"strings"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

const dayText = "2 Jan 2006"

func (s *service) rules(ws int64) Row {
	r, _ := s.a.DB.One("SELECT * FROM keeping WHERE workspace_id=?", ws)
	if r == nil {
		r = Row{"workspace_id": ws, "sound_days": int64(0), "all_days": int64(0), "holds": int64(1), "starts_at": int64(0)}
	}
	return r
}

func (s *service) keepRoutes() {
	a := s.a
	a.Member("GET /app/keeping", "viewer", func(c *platform.Ctx) error {
		k := s.rules(c.WSID())
		return c.Render("keeping", Row{"Title": "Keeping", "K": k, "Waiting": k.I("starts_at") > platform.Now(), "Mine": a.DB.Int("SELECT COUNT(*) FROM recordings WHERE workspace_id=? AND user_id=?", c.WSID(), c.UID()), "Held": a.DB.Int("SELECT COUNT(*) FROM recordings WHERE workspace_id=? AND user_id=? AND hold=1", c.WSID(), c.UID())})
	})
	a.Member("POST /app/keeping", "manager", func(c *platform.Ctx) error {
		days := func(k string) int64 { return max(0, min(36500, Row{"n": c.F(k)}.I("n"))) }
		sound, all := days("sound_days"), days("all_days")
		holds := c.F("holds") == "1"
		// the first count is shown before the rule is saved, and saved rules wait for a day
		if c.F("sure") != "1" {
			now := platform.Now()
			count := func(d int64, extra string) int64 {
				if d == 0 {
					return 0
				}
				return a.DB.Int("SELECT COUNT(*) FROM recordings WHERE workspace_id=? AND created_at<? AND (hold=0 OR ?)"+extra, c.WSID(), now+86400-d*86400, !holds)
			}
			return c.Render("keeping", Row{"Title": "Keeping", "Ask": true, "K": Row{"sound_days": sound, "all_days": all, "holds": holds}, "LoseSound": count(sound, " AND file<>''"), "LoseAll": count(all, "")})
		}
		if _, err := a.DB.Run("INSERT INTO keeping(workspace_id,sound_days,all_days,holds,starts_at) VALUES(?1,?2,?3,?4,?5) ON CONFLICT(workspace_id) DO UPDATE SET sound_days=?2,all_days=?3,holds=?4,starts_at=?5", c.WSID(), sound, all, holds, platform.Now()+86400); err != nil {
			return err
		}
		c.Audit("keeping.rules", "")
		a.NotifyWorkspace(c.WSID(), "viewer", "The rules for keeping recordings changed. They take effect tomorrow.", "/app/keeping")
		return c.Go("/app/keeping", "Saved. The rules take effect in 24 hours.")
	})
	a.Member("POST /app/recordings/{id}/keep", "viewer", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), owns)
		if err != nil {
			return err
		}
		day := c.F("delete_on")
		if day != "" && (!validDay(day) || day <= time.Now().UTC().Format("2006-01-02")) {
			return platform.UserError("Choose a day after today.")
		}
		hold := c.F("hold") == "1"
		if hold && !s.rules(c.WSID()).B("holds") {
			return platform.UserError("The rules of this workspace allow no exceptions.")
		}
		if _, err := a.DB.Run("UPDATE recordings SET delete_on=?,hold=? WHERE id=?", day, hold, r.I("id")); err != nil {
			return err
		}
		return c.Go(at(r)+"?tab=details", "Saved.")
	})
}

// fate says in words when the sound and the recording will be deleted.
func (s *service) fate(r Row) []string {
	k, out := s.rules(r.I("workspace_id")), []string{}
	day := func(d int64) string {
		return time.Unix(max(r.I("created_at")+d*86400, k.I("starts_at")), 0).UTC().Format(dayText)
	}
	free := r.B("hold") && k.B("holds")
	if d := k.I("sound_days"); d > 0 && !free && r.S("file") != "" {
		out = append(out, "The sound will be deleted on "+day(d)+".")
	}
	if d := k.I("all_days"); d > 0 && !free {
		out = append(out, "Everything will be deleted on "+day(d)+".")
	}
	if t, err := time.Parse("2006-01-02", r.S("delete_on")); err == nil {
		out = append(out, "Everything will be deleted on "+t.Format(dayText)+", as you chose.")
	}
	if free && (k.I("sound_days") > 0 || k.I("all_days") > 0) {
		out = append(out, "This recording is exempt from the workspace rules.")
	}
	return out
}

// sweep deletes what has reached the end of its time, and files that no record needs.
func (s *service) sweep(now int64) {
	db, gone := s.a.DB, 0
	each := func(what string, do func(int64) error, q string, args ...any) {
		rs, err := db.All(q+" LIMIT 500", args...)
		if err != nil {
			slog.Error("sweep", "step", what, "err", err)
			return
		}
		for _, r := range rs {
			if err := do(r.I("id")); err != nil {
				slog.Error("sweep", "step", what, "err", err)
				continue
			}
			gone++
			if what != "upload" {
				_, _ = db.Insert("audit", Row{"workspace_id": r.I("workspace_id"), "action": "keeping." + what, "detail": r.S("id"), "created_at": now})
			}
		}
	}
	today := time.Unix(now, 0).UTC().Format("2006-01-02")
	each("delete", s.destroy, "SELECT id,workspace_id FROM recordings WHERE delete_on<>'' AND delete_on<=?", today)
	each("delete", s.destroy, "SELECT r.id,r.workspace_id FROM recordings r JOIN keeping k ON k.workspace_id=r.workspace_id WHERE k.all_days>0 AND k.starts_at<=?1 AND r.created_at<=?1-k.all_days*86400 AND NOT(r.hold=1 AND k.holds=1)", now)
	each("sound", s.silence, "SELECT r.id,r.workspace_id FROM recordings r JOIN keeping k ON k.workspace_id=r.workspace_id WHERE k.sound_days>0 AND k.starts_at<=?1 AND r.file<>'' AND r.created_at<=?1-k.sound_days*86400 AND NOT(r.hold=1 AND k.holds=1)", now)
	// private recordings of people who left the workspace: nobody can open them, so they go after 30 days
	const member = "EXISTS(SELECT 1 FROM members m WHERE m.workspace_id=recordings.workspace_id AND m.user_id=recordings.user_id)"
	const shared = "EXISTS(SELECT 1 FROM grants g WHERE g.recording_id=recordings.id)"
	_, _ = db.Run("UPDATE recordings SET alone_since=0 WHERE alone_since>0 AND (" + member + " OR " + shared + ")")
	_, _ = db.Run("UPDATE recordings SET alone_since=? WHERE alone_since=0 AND NOT "+member+" AND NOT "+shared, now)
	each("delete", s.destroy, "SELECT id,workspace_id FROM recordings WHERE alone_since>0 AND alone_since<=?", now-30*86400)
	each("upload", func(id int64) error {
		if !s.busy.try(id) {
			return nil
		}
		defer s.busy.free(id)
		u, err := db.One("SELECT file,state FROM uploads WHERE id=?", id)
		if err != nil || u == nil {
			return err
		}
		if _, err := db.Run("DELETE FROM uploads WHERE id=?", id); err != nil {
			return err
		}
		if u.S("state") == "open" {
			s.erase(u.S("file"))
		}
		return nil
	}, "SELECT id,workspace_id FROM uploads WHERE updated_at<?", now-7*86400)
	s.strays(now)
	if gone > 0 {
		s.settle()
	}
}

// strays removes files that belong to nothing, for example after a power failure.
func (s *service) strays(now int64) {
	d, err := s.media.Open(".")
	if err != nil {
		return
	}
	defer d.Close()
	files, _ := d.ReadDir(-1)
	for _, f := range files {
		if in, err := f.Info(); err != nil || !in.Mode().IsRegular() || in.ModTime().Unix() > now-3600 || len(f.Name()) != 32 || strings.Trim(f.Name(), "0123456789abcdef") != "" {
			continue
		}
		var n int
		err := s.a.DB.QueryRow("SELECT (SELECT COUNT(*) FROM recordings WHERE file=?1)+(SELECT COUNT(*) FROM uploads WHERE file=?1 AND state='open')", f.Name()).Scan(&n)
		if err == nil && n == 0 {
			s.erase(f.Name())
		} else if err != nil && err != sql.ErrNoRows {
			return
		}
	}
}
