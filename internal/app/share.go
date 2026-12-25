package app

import (
	"fmt"
	"net/mail"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// shares lists links with their state.
func (s *service) shares(c *platform.Ctx, where string, args ...any) []Row {
	rs, _ := s.a.DB.All("SELECT s.*,r.title AS recording,n.title AS note FROM shares s JOIN recordings r ON r.id=s.recording_id LEFT JOIN notes n ON n.id=s.note_id WHERE s.workspace_id=? AND s.user_id=? AND "+where+" ORDER BY s.id DESC LIMIT 300", append([]any{c.WSID(), c.UID()}, args...)...)
	for _, r := range rs {
		switch {
		case r.I("withdrawn_at") > 0:
			r["status"] = "withdrawn"
		case r.I("expires_at") <= platform.Now():
			r["status"] = "ended"
		default:
			r["status"], r["url"] = "open", s.a.Cfg.BaseURL+"/s/"+s.a.Open(r.S("sealed"))
		}
		delete(r, "sealed")
		delete(r, "hash")
	}
	return rs
}

func (s *service) shareRoutes() {
	a := s.a
	a.Member("GET /app/shares", "viewer", func(c *platform.Ctx) error {
		return c.Render("shares", Row{"Title": "Links", "Rows": s.shares(c, "1=1")})
	})
	a.Member("POST /app/recordings/{id}/shares", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), owns)
		if err != nil {
			return err
		}
		x := Row{"workspace_id": c.WSID(), "user_id": c.UID(), "recording_id": r.I("id"), "transcript": c.F("transcript") == "1", "sound": c.F("sound") == "1" && r.S("file") != "", "label": platform.Trunc(120, clean(c.F("label"))), "created_at": platform.Now()}
		if n := (Row{"n": c.F("note_id")}).I("n"); n > 0 {
			if a.DB.Int("SELECT COUNT(*) FROM notes WHERE id=? AND recording_id=?", n, r.I("id")) == 0 {
				return platform.UserError("This note does not belong to the recording.")
			}
			x["note_id"] = n
		}
		if x["note_id"] == nil && !x.B("transcript") && !x.B("sound") {
			return platform.UserError("Choose what the link should show.")
		}
		end, err := time.Parse("2006-01-02", c.F("until"))
		now := time.Now().UTC()
		if err != nil || !end.After(now.Add(-24*time.Hour)) || end.After(now.AddDate(1, 0, 1)) {
			return platform.UserError("Choose an end date from today up to one year ahead.")
		}
		x["expires_at"] = end.Unix() + 86399 // the whole last day counts
		to := c.F("email")
		if to != "" {
			m, err := mail.ParseAddress(to)
			if err != nil || len(to) > 200 {
				return platform.UserError("The email address is not valid.")
			}
			if to = m.Address; !a.Allow(fmt.Sprintf("sharemail:%d", c.UID()), 20, time.Hour) {
				return platform.UserError("You have sent 20 links in an hour. Please wait before the next one.")
			}
		}
		token := platform.Token(20)
		x["hash"], x["sealed"] = platform.Hash(token), a.Seal(token)
		id, err := a.DB.Insert("shares", x)
		if err != nil {
			return err
		}
		c.Audit("share.create", fmt.Sprint(id))
		msg := "Link created. It ends on " + end.Format(dayText) + "."
		if to != "" {
			a.MailPrivate(to, c.User.S("name")+" shared “"+platform.Trunc(80, r.S("title"))+"” with you", c.User.S("name")+" shared a document from "+a.Brand.Name+" with you.\n\n"+a.Cfg.BaseURL+"/s/"+token+"\n\nThe link ends on "+end.Format(dayText)+". Anybody who has the link can open it.")
			if msg += " It was sent by email."; a.Cfg.SMTPHost == "" {
				msg = "Link created. Email is not set up on this server, so copy the link and send it yourself."
			}
		}
		return c.Go(at(r)+"?tab=sharing", msg)
	})
	a.Member("POST /app/shares/{id}/withdraw", "viewer", func(c *platform.Ctx) error {
		n, err := a.DB.Changed("UPDATE shares SET withdrawn_at=? WHERE id=? AND workspace_id=? AND user_id=? AND withdrawn_at=0", platform.Now(), c.ID("id"), c.WSID(), c.UID())
		if err != nil {
			return err
		}
		if n == 0 {
			return platform.ErrNotFound
		}
		c.Audit("share.withdraw", c.R.PathValue("id"))
		return c.Go("/app/shares", "The link does not work any more.")
	})
	a.Public("GET /s/{token}", func(c *platform.Ctx) error {
		x, r, err := s.open(c)
		if err != nil {
			return err
		}
		if x == nil {
			c.W.WriteHeader(404)
			return c.Render("gone", Row{"Title": "This link has ended"})
		}
		if a.Allow("opened:"+x.S("id")+":"+c.IP(), 1, 10*time.Minute) {
			_, _ = a.DB.Run("UPDATE shares SET opened=opened+1,last_opened=? WHERE id=?", platform.Now(), x.I("id"))
		}
		d := Row{"Title": r.S("title"), "R": r, "X": x, "Length": length(r), "Token": c.R.PathValue("token")}
		if x.I("note_id") > 0 {
			n, err := a.DB.One("SELECT * FROM notes WHERE id=?", x.I("note_id"))
			if err != nil {
				return err
			}
			d["N"], d["Title"] = n, n.S("title")
			if d["Sections"], err = s.sections(n.I("id")); err != nil {
				return err
			}
		}
		if x.B("transcript") {
			if d["Lines"], err = s.lines(r.I("id")); err != nil {
				return err
			}
			voices(d["Lines"].([]Row))
		}
		d["Data"] = Row{"id": 0, "ms": r.I("ms"), "sound": x.B("sound") && r.S("file") != "", "peaks": x.B("sound") && r.B("has_peaks"), "base": "/s/" + c.R.PathValue("token"), "edit": false, "marks": []Row{}, "timed": r.B("timed")}
		return c.Render("shared", d)
	})
	a.Public("GET /s/{token}/audio", func(c *platform.Ctx) error {
		x, r, err := s.open(c)
		if err != nil {
			return err
		}
		if x == nil || !x.B("sound") {
			return platform.ErrNotFound
		}
		return s.serve(c, r)
	})
	a.Public("GET /s/{token}/peaks", func(c *platform.Ctx) error {
		x, r, err := s.open(c)
		if err != nil {
			return err
		}
		if x == nil || !x.B("sound") {
			return platform.ErrNotFound
		}
		return s.servePeaks(c, r.I("id"))
	})
}

// open checks a link: it must not be withdrawn or over, and the person who made it must still belong to the workspace.
func (s *service) open(c *platform.Ctx) (Row, Row, error) {
	h := c.W.Header()
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "private, no-store")
	x, err := s.a.DB.One(`SELECT s.* FROM shares s JOIN workspaces w ON w.id=s.workspace_id AND w.status='active' JOIN members m ON m.workspace_id=s.workspace_id AND m.user_id=s.user_id JOIN users u ON u.id=s.user_id AND u.status='active'
WHERE s.hash=? AND s.withdrawn_at=0 AND s.expires_at>?`, platform.Hash(c.R.PathValue("token")), platform.Now())
	if err != nil || x == nil {
		return nil, nil, err
	}
	r, err := s.a.DB.One("SELECT "+recCols+" FROM recordings r WHERE r.id=?", x.I("recording_id"))
	if err != nil || r == nil {
		return nil, nil, err
	}
	return x, r, nil
}
