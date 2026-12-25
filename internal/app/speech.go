package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/media"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// connection is a speech service with the usual /audio/transcriptions address.
type connection struct {
	base, model, key, lang string
	private, own           bool
	minutes                int64
}

func (x connection) ready() bool { return x.base != "" && x.model != "" }

// connection returns the service of the workspace, or the one of the whole server.
func (s *service) connection(ws Row) connection {
	r, _ := s.a.DB.One("SELECT * FROM speech WHERE workspace_id=?", ws.I("id"))
	x := s.shared
	if r.S("base") != "" && r.S("model") != "" {
		x = connection{base: r.S("base"), model: r.S("model"), key: s.a.Open(r.S("token")), private: s.a.Cfg.AllowPrivateNet, own: true}
	}
	x.lang, x.minutes = r.S("lang"), max(1, min(20, r.I("minutes")))
	if r == nil {
		x.minutes = 5
	}
	return x
}

// maxPiece stays under the usual limit of 25 MB for one request.
const maxPiece = 24 << 20

func (s *service) speechRoutes() {
	a := s.a
	a.Member("GET /app/speech", "manager", func(c *platform.Ctx) error {
		r, err := a.DB.One("SELECT * FROM speech WHERE workspace_id=?", c.WSID())
		if err != nil {
			return err
		}
		if r == nil {
			r = Row{"minutes": 5}
		}
		lim := a.PlanOf(c.WS).Limits["minutes"]
		return c.Render("speech", Row{"Title": "Speech service", "R": r, "HasKey": r.S("token") != "", "Shared": s.shared.ready(), "Ready": s.connection(c.WS).ready(), "Minutes": a.Used(c.WSID(), "minutes"), "Max": lim, "Private": a.Cfg.AllowPrivateNet})
	})
	a.Member("POST /app/speech", "manager", func(c *platform.Ctx) error {
		old, err := a.DB.One("SELECT * FROM speech WHERE workspace_id=?", c.WSID())
		if err != nil {
			return err
		}
		base := strings.TrimRight(c.F("base"), "/")
		if base != "" && !strings.HasPrefix(base, "https://") && !strings.HasPrefix(base, "http://") {
			return platform.UserError("The address must start with http:// or https://.")
		}
		if base != "" && c.F("model") == "" {
			return platform.UserError("Name the model, for example whisper-1.")
		}
		if l := c.F("lang"); l != "" && len(l) != 2 {
			return platform.UserError("Write the language as two letters, such as en or bn.")
		}
		token := old.S("token")
		if base != old.S("base") || c.F("clear") == "1" {
			token = "" // a stored key never goes to a different address
		}
		if v := c.F("token"); v != "" {
			token = a.Seal(v)
		}
		minutes := max(1, min(20, Row{"n": c.F("minutes")}.I("n")))
		if _, err := a.DB.Run("INSERT INTO speech(workspace_id,base,model,token,lang,minutes) VALUES(?1,?2,?3,?4,?5,?6) ON CONFLICT(workspace_id) DO UPDATE SET base=?2,model=?3,token=?4,lang=?5,minutes=?6", c.WSID(), platform.Trunc(500, base), platform.Trunc(200, c.F("model")), token, strings.ToLower(c.F("lang")), minutes); err != nil {
			return err
		}
		c.Audit("speech.settings", "")
		return c.Go("/app/speech", "Speech service saved.")
	})
	a.Member("POST /app/speech/test", "manager", func(c *platform.Ctx) error {
		x := s.connection(c.WS)
		if !x.ready() {
			return platform.UserError("No speech service is connected.")
		}
		if !a.Allow(fmt.Sprintf("speechtest:%d", c.WSID()), 6, time.Minute) {
			return platform.UserError("Please wait a minute before the next test.")
		}
		ctx, cancel := context.WithTimeout(c.R.Context(), 40*time.Second)
		defer cancel()
		if _, err := x.hear(ctx, tone(), "audio/wav", "wav", "", ""); err != nil {
			return c.Fail("/app/speech", "The test failed. "+sentence(err))
		}
		return c.Go("/app/speech", "The service answered. It is ready for transcripts.")
	})
	a.Member("POST /app/recordings/{id}/transcribe", "editor", func(c *platform.Ctx) error {
		r, err := s.quiet(c)
		if err != nil {
			return err
		}
		if err := s.start(c.WS, r, c.F("replace") == "1"); err != nil {
			return err
		}
		c.Audit("recording.transcribe", r.S("id"))
		return c.Go(at(r), "Transcription started. You can leave this page.")
	})
	a.Member("POST /app/recordings/{id}/resume", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		if err := s.resume(c.WS, r); err != nil {
			return err
		}
		return c.Go(at(r), "The missing pieces are sent again.")
	})
	a.Member("POST /app/recordings/{id}/stop", "editor", func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), edits)
		if err != nil {
			return err
		}
		if r.S("state") != "running" {
			return platform.UserError("Nothing is running.")
		}
		s.halt(r.I("id"))
		if err := s.tx(func(t *sql.Tx) error {
			if _, err := t.Exec("UPDATE pieces SET state='failed',problem='Stopped by a person.' WHERE recording_id=? AND state IN('waiting','running')", r.I("id")); err != nil {
				return err
			}
			_, err := t.Exec("UPDATE recordings SET state='failed',run='',problem='Stopped by a person.' WHERE id=?", r.I("id"))
			return err
		}); err != nil {
			return err
		}
		return c.Go(at(r), "Stopped. Finished pieces stay.")
	})
	a.Member("GET /app/recordings/{id}/state", "viewer", answers(func(c *platform.Ctx) error {
		r, err := s.recording(c, c.ID("id"), reads)
		if err != nil {
			return err
		}
		return c.JSON(200, s.progress(r))
	}))
}

func (s *service) progress(r Row) Row {
	p, _ := s.a.DB.One("SELECT COUNT(*) AS total,COALESCE(SUM(state='done'),0) AS done,COALESCE(SUM(state='failed'),0) AS failed FROM pieces WHERE recording_id=?", r.I("id"))
	return Row{"id": r.I("id"), "state": r.S("state"), "problem": r.S("problem"), "pieces": p.I("total"), "done": p.I("done"), "failed": p.I("failed")}
}

var errNoSpeech = platform.UserError("No speech service is connected, so Faircopy cannot listen to the recording. A manager can connect one under Speech service. Until then you can type the transcript or import SRT, VTT or text.")

// start plans the pieces of a recording and puts them in the queue.
func (s *service) start(ws, r Row, sure bool) error {
	x := s.connection(ws)
	id := r.I("id")
	switch {
	case r.S("file") == "":
		return platform.UserError("This recording has no sound.")
	case !x.ready():
		return errNoSpeech
	case !sure && s.a.DB.Int("SELECT COUNT(*) FROM lines WHERE recording_id=?", id) > 0:
		return platform.UserError("There is a transcript already. Tick the box to replace it.")
	}
	f, err := s.media.Open(r.S("file"))
	if err != nil {
		return platform.UserError("The sound file is missing.")
	}
	defer f.Close()
	m, err := media.Open(f, r.I("bytes"))
	if err != nil {
		return platform.UserError("The sound file cannot be read any more.")
	}
	p, _ := s.a.DB.One("SELECT peaks FROM recordings WHERE id=?", id)
	cuts := plan(m, x.minutes*60000, []byte(p.S("peaks")))
	run := platform.Token(8)
	return s.tx(func(t *sql.Tx) error {
		res, err := t.Exec("UPDATE recordings SET state='running',problem='',run=?,timed=1,edited=0,updated_at=? WHERE id=? AND state<>'running'", run, platform.Now(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return platform.UserError("The transcription is running already.")
		}
		for _, q := range []string{"DELETE FROM pieces WHERE recording_id=?", "DELETE FROM lines WHERE recording_id=?"} {
			if _, err := t.Exec(q, id); err != nil {
				return err
			}
		}
		for i := 0; i+1 < len(cuts); i++ {
			if _, err := t.Exec("INSERT INTO pieces(recording_id,n,from_ms,to_ms) VALUES(?,?,?,?)", id, i+1, cuts[i], cuts[i+1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// plan chooses where to cut. With a known waveform it looks for the quietest moment near each boundary.
func plan(m *media.File, step int64, peaks []byte) []int64 {
	for step > 30000 && m.Size(0, step) > maxPiece {
		step /= 2
	}
	cuts := []int64{0}
	for at := int64(0); m.Ms-at > step+step/10; {
		next := at + step
		for m.Size(at, next) > maxPiece && next-at > 2000 { // a dense stretch
			next = at + (next-at)/2
		}
		near := min(15000, (next-at)/4)
		if lo, hi := (next-near)/100, next/100; hi < int64(len(peaks)) {
			best, sum := hi, math.MaxInt
			for i := lo; i < hi; i++ {
				n := 0
				for k := max(0, i-2); k <= min(int64(len(peaks))-1, i+2); k++ {
					n += int(peaks[k])
				}
				if n < sum {
					best, sum = i, n
				}
			}
			next = best*100 + 50
		}
		cuts, at = append(cuts, next), next
	}
	return append(cuts, m.Ms+1000) // the end is open, so no last word is lost
}

func (s *service) resume(ws, r Row) error {
	if !s.connection(ws).ready() {
		return errNoSpeech
	}
	return s.tx(func(t *sql.Tx) error {
		res, err := t.Exec("UPDATE pieces SET state='waiting',tries=0,next_at=0,problem='' WHERE recording_id=? AND state='failed'", r.I("id"))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return platform.UserError("No piece is missing.")
		}
		_, err = t.Exec("UPDATE recordings SET state='running',problem='',run=CASE WHEN run='' THEN ? ELSE run END WHERE id=?", platform.Token(8), r.I("id"))
		return err
	})
}

// transcribeNext works on one waiting piece. Three of these loops run side by side.
func (s *service) transcribeNext(bg context.Context) {
	p, err := s.a.DB.One("UPDATE pieces SET state='running' WHERE id=(SELECT p.id FROM pieces p WHERE p.state='waiting' AND p.next_at<=? ORDER BY p.n,p.id LIMIT 1) AND state='waiting' RETURNING *", platform.Now())
	if err != nil || p == nil {
		return
	}
	id := p.I("recording_id")
	r, err := s.a.DB.One("SELECT "+recCols+" FROM recordings r WHERE r.id=?", id)
	if err != nil || r == nil || r.S("state") != "running" {
		_, _ = s.a.DB.Run("UPDATE pieces SET state='failed' WHERE id=?", p.I("id"))
		return
	}
	ctx, cancel := context.WithTimeout(bg, 6*time.Minute)
	defer cancel()
	s.mu.Lock()
	s.stop[id] = append(s.stop[id], cancel)
	s.mu.Unlock()
	ls, start, err := s.listen(ctx, r, p)
	s.conclude(bg, r, p, ls, start, err)
}

// listen cuts out a piece and asks the speech service for its text.
func (s *service) listen(ctx context.Context, r, p Row) ([]Line, int64, error) {
	ws, err := s.a.DB.One("SELECT * FROM workspaces WHERE id=?", r.I("workspace_id"))
	if err != nil || ws == nil {
		return nil, 0, platform.UserError("The workspace does not exist any more.")
	}
	x := s.connection(ws)
	if !x.ready() {
		return nil, 0, errNoSpeech
	}
	f, err := s.media.Open(r.S("file"))
	if err != nil {
		return nil, 0, platform.UserError("The sound file is missing.")
	}
	defer f.Close()
	m, err := media.Open(f, r.I("bytes"))
	if err != nil {
		return nil, 0, platform.UserError("The sound file cannot be read any more.")
	}
	var b bytes.Buffer
	start, err := m.Cut(&b, p.I("from_ms"), p.I("to_ms"))
	if err == media.ErrEmpty {
		return nil, p.I("from_ms"), nil
	} else if err != nil {
		return nil, 0, platform.UserError("This part of the sound file cannot be read.")
	}
	if !p.B("paid") {
		// whole minutes, counted so that all pieces together cost what the recording costs
		cost := (min(p.I("to_ms"), r.I("ms"))+59999)/60000 - (p.I("from_ms")+59999)/60000
		if err := s.a.Spend(r.I("workspace_id"), "minutes", cost); err != nil {
			return nil, 0, err
		}
		_, _ = s.a.DB.Run("UPDATE pieces SET paid=1 WHERE id=?", p.I("id"))
	}
	lang := r.S("lang")
	if lang == "" {
		lang = x.lang
	}
	terms := s.terms(r.I("workspace_id"))
	hint := []string{}
	for _, t := range terms {
		hint = append(hint, t.S("word"))
	}
	ls, err := x.hear(ctx, b.Bytes(), m.Type, m.Ext, lang, platform.Trunc(800, strings.Join(hint, ", ")))
	if err != nil {
		return nil, 0, err
	}
	end := min(p.I("to_ms"), r.I("ms")) - start
	cs := corrections(terms)
	out := []Line{}
	for _, l := range ls {
		l.Start, l.End = max(0, min(l.Start, end)), max(0, min(l.End, end))
		l.End = max(l.Start, l.End)
		if l.Text = platform.Trunc(lineLen, correct(cs, l.Text)); l.Text == "" {
			continue
		}
		if l.Who != "" && p.I("n") > 1 { // the service counts speakers anew in every piece
			l.Who += fmt.Sprintf(", part %d", p.I("n"))
		}
		out = append(out, l)
	}
	return out, start, nil
}

// conclude stores the result of a piece, or plans another attempt.
func (s *service) conclude(bg context.Context, r, p Row, ls []Line, start int64, fail error) {
	if bg.Err() != nil { // the server stops: the piece starts again next time
		return
	}
	id := r.I("id")
	finished := ""
	err := s.tx(func(t *sql.Tx) error {
		// a recording that was deleted, stopped or started again does not take old results
		var run string
		if err := t.QueryRow("SELECT run FROM recordings WHERE id=?", id).Scan(&run); err != nil || run != r.S("run") {
			return nil
		}
		if fail != nil {
			var ue platform.UserError
			passing := !errors.As(fail, &ue)
			var sf *speechFailure
			if errors.As(fail, &sf) {
				passing = sf.passing
			}
			if tries := p.I("tries") + 1; passing && tries < 4 {
				_, err := t.Exec("UPDATE pieces SET state='waiting',tries=?,next_at=?,problem=? WHERE id=?", tries, platform.Now()+[]int64{0, 2, 10, 40}[tries], sentence(fail), p.I("id"))
				return err
			}
			if _, err := t.Exec("UPDATE pieces SET state='failed',problem=? WHERE id=?", sentence(fail), p.I("id")); err != nil {
				return err
			}
		} else {
			if _, err := t.Exec("DELETE FROM lines WHERE recording_id=? AND piece=?", id, p.I("n")); err != nil {
				return err
			}
			if err := putLines(t, id, p.I("n"), start, ls); err != nil {
				return err
			}
			if _, err := t.Exec("UPDATE pieces SET state='done',problem='' WHERE id=?", p.I("id")); err != nil {
				return err
			}
		}
		var open, failed, lines int
		if err := t.QueryRow("SELECT COALESCE(SUM(state IN('waiting','running')),0),COALESCE(SUM(state='failed'),0),(SELECT COUNT(*) FROM lines WHERE recording_id=?1) FROM pieces WHERE recording_id=?1", id).Scan(&open, &failed, &lines); err != nil {
			return err
		}
		if open > 0 {
			return nil
		}
		state, problem := "done", ""
		switch {
		case failed > 0:
			state = "failed"
			_ = t.QueryRow("SELECT problem FROM pieces WHERE recording_id=? AND state='failed' ORDER BY n LIMIT 1", id).Scan(&problem)
		case lines == 0:
			problem = "The speech service heard no words."
		}
		finished = state
		_, err := t.Exec("UPDATE recordings SET state=?,problem=?,updated_at=? WHERE id=?", state, problem, platform.Now(), id)
		return err
	})
	if err != nil {
		slog.Error("a transcript piece was not stored", "recording", id, "err", err)
		_, _ = s.a.DB.Run("UPDATE pieces SET state='waiting',next_at=? WHERE id=?", platform.Now()+5, p.I("id"))
	}
	if finished != "" {
		s.mu.Lock()
		delete(s.stop, id)
		s.mu.Unlock()
		msg := "A transcript is ready"
		if finished == "failed" {
			msg = "A transcript is incomplete"
		}
		s.a.Notify(r.I("user_id"), msg, fmt.Sprintf("/app/recordings/%d", id))
	}
	s.tell(r.I("user_id"), id)
}

// speechFailure has a text that is safe to show: no address, no key and no words of the service.
type speechFailure struct {
	text    string
	status  int
	passing bool
}

func (f *speechFailure) Error() string { return f.text }

// sentence turns a problem into words for people.
func sentence(err error) string {
	var ue platform.UserError
	var sf *speechFailure
	var mf *agent.Failure
	switch {
	case errors.As(err, &ue):
		return ue.Error()
	case errors.As(err, &sf):
		return sf.text
	case errors.As(err, &mf):
		return strings.ToUpper(mf.Error()[:1]) + mf.Error()[1:] + "."
	}
	slog.Warn("unexpected problem", "err", err)
	return "Something went wrong. Please try again."
}

func (x connection) send(ctx context.Context, sound []byte, kind, ext, lang, hint, format string) ([]byte, error) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	_ = w.WriteField("model", x.model)
	_ = w.WriteField("response_format", format)
	if format == "verbose_json" {
		_ = w.WriteField("timestamp_granularities[]", "segment")
		_ = w.WriteField("timestamp_granularities[]", "word")
	}
	if lang != "" {
		_ = w.WriteField("language", lang)
	}
	if hint != "" {
		_ = w.WriteField("prompt", hint)
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="piece.`+ext+`"`)
	h.Set("Content-Type", kind)
	part, err := w.CreatePart(h)
	if err == nil {
		_, err = part.Write(sound)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return nil, err
	}
	rq, err := http.NewRequestWithContext(ctx, "POST", x.base+"/audio/transcriptions", &b)
	if err != nil {
		return nil, &speechFailure{text: "The address of the speech service is not valid."}
	}
	rq.Header.Set("Content-Type", w.FormDataContentType())
	if x.key != "" {
		rq.Header.Set("Authorization", "Bearer "+x.key)
	}
	cl := agent.Client(x.private, 5*time.Minute)
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // the key and the sound go to one address only
	rs, err := cl.Do(rq)
	if err != nil {
		slog.Warn("speech request failed", "err", err)
		var ne net.Error
		switch {
		case errors.Is(err, context.Canceled):
			return nil, &speechFailure{text: "The request was stopped."}
		case strings.Contains(err.Error(), "addresses are blocked"):
			return nil, &speechFailure{text: "The address of the speech service is private, and this server does not allow private addresses."}
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
			return nil, &speechFailure{text: "The speech service did not answer in time.", passing: true}
		}
		return nil, &speechFailure{text: "The speech service could not be reached.", passing: true}
	}
	defer rs.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rs.Body, 16<<20))
	if err != nil {
		return nil, &speechFailure{text: "The answer of the speech service broke off.", passing: true}
	}
	if rs.StatusCode != 200 {
		slog.Warn("speech service refused the request", "status", rs.StatusCode, "answer", platform.Trunc(300, string(raw)))
		f := &speechFailure{text: fmt.Sprintf("The speech service answered with error %d", rs.StatusCode), status: rs.StatusCode, passing: rs.StatusCode == 429 || rs.StatusCode >= 500}
		switch rs.StatusCode {
		case 401, 403:
			f.text += ": it refused the key"
		case 404:
			f.text += ": check the address and the model name"
		case 413:
			f.text += ": the piece is too large, choose shorter pieces"
		case 429:
			f.text += ": too many requests or no credit left"
		}
		f.text += "."
		return nil, f
	}
	return raw, nil
}

// hear returns the lines of a piece, with times counted from its start.
func (x connection) hear(ctx context.Context, sound []byte, kind, ext, lang, hint string) ([]Line, error) {
	raw, err := x.send(ctx, sound, kind, ext, lang, hint, "verbose_json")
	var sf *speechFailure
	if errors.As(err, &sf) && (sf.status == 400 || sf.status == 422) { // some models answer with plain JSON only
		raw, err = x.send(ctx, sound, kind, ext, lang, hint, "json")
	}
	if err != nil {
		return nil, err
	}
	f, err := media.Open(bytes.NewReader(sound), int64(len(sound)))
	length := int64(0)
	if err == nil {
		length = f.Ms
	}
	return understand(raw, length)
}

type heardWord struct {
	Word       string
	Start, End float64
}

// understand reads the answer of a speech service.
func understand(raw []byte, length int64) ([]Line, error) {
	var in struct {
		Text     *string
		Segments []struct {
			Start, End float64
			Text       string
			Speaker    any
			Words      []heardWord
		}
		Words []heardWord
	}
	if json.Unmarshal(raw, &in) != nil || in.Text == nil && in.Segments == nil {
		return nil, &speechFailure{text: "The speech service sent an answer that cannot be read.", passing: true}
	}
	ms := func(v float64) int64 {
		if v != v || v < 0 {
			return 0
		}
		return int64(min(v, 90000) * 1000)
	}
	out, w := []Line{}, 0
	for _, g := range in.Segments {
		if len(out) >= maxLines {
			break
		}
		l := Line{Start: ms(g.Start), End: ms(g.End), Text: clean(g.Text)}
		if l.Text == "" {
			continue
		}
		switch v := g.Speaker.(type) {
		case string:
			if l.Who = name(v); len(l.Who) == 1 {
				l.Who = "Speaker " + l.Who
			}
		case float64:
			l.Who = fmt.Sprintf("Speaker %d", int(v)+1)
		}
		ws := g.Words
		if len(ws) == 0 && len(in.Words) > 0 { // words of the whole piece: take those that begin inside this segment
			for w < len(in.Words) && in.Words[w].Start < g.Start-.05 {
				w++
			}
			from := w
			for w < len(in.Words) && in.Words[w].Start < g.End-.01 {
				w++
			}
			ws = in.Words[from:w]
		}
		for _, v := range ws {
			if strings.TrimSpace(v.Word) != "" {
				l.Times = append(l.Times, [2]int64{ms(v.Start), ms(v.End)})
			}
		}
		out = append(out, l)
	}
	if len(out) == 0 && in.Text != nil && clean(*in.Text) != "" { // no times at all: spread the sentences over the piece
		out = shorter(Line{End: length, Text: clean(*in.Text)})
	}
	slices.SortStableFunc(out, func(a, b Line) int { return int(a.Start - b.Start) })
	return out, nil
}

// tone is a second of quiet sound for the connection test.
func tone() []byte {
	b := []byte("RIFF\x24\x7d\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data\x00\x7d\x00\x00")
	for i := range 16000 {
		v := int16(900 * math.Sin(float64(i)*2*math.Pi*330/16000))
		b = append(b, byte(v), byte(uint16(v)>>8))
	}
	return b
}
