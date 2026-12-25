package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/agent"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// Row is a database record.
type Row = platform.Row

type service struct {
	a       *platform.App
	bg      context.Context
	media   *os.Root
	shared  connection // speech service of the whole server
	space   sync.Mutex // guards decisions about storage
	busy    keyed      // one writer for each upload
	reading chan struct{}
	filling chan struct{}
	mu      sync.Mutex
	stop    map[int64][]context.CancelFunc // running transcriptions by recording
}

const schema = `
CREATE TABLE IF NOT EXISTS folders(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, name TEXT NOT NULL, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS recordings(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, title TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'other', source TEXT NOT NULL DEFAULT 'upload', held_on TEXT NOT NULL DEFAULT '', place TEXT NOT NULL DEFAULT '', folder_id INTEGER NOT NULL DEFAULT 0,
 consent TEXT NOT NULL DEFAULT '', consent_note TEXT NOT NULL DEFAULT '', file TEXT NOT NULL DEFAULT '', type TEXT NOT NULL DEFAULT '', bytes INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0, damaged INTEGER NOT NULL DEFAULT 0, peaks BLOB, lang TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL DEFAULT 'none', problem TEXT NOT NULL DEFAULT '', run TEXT NOT NULL DEFAULT '', timed INTEGER NOT NULL DEFAULT 1, edited INTEGER NOT NULL DEFAULT 0, hold INTEGER NOT NULL DEFAULT 0, delete_on TEXT NOT NULL DEFAULT '', sound_deleted_at INTEGER NOT NULL DEFAULT 0, alone_since INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS tags(recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, name TEXT NOT NULL, PRIMARY KEY(recording_id,name)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS grants(recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, user_id INTEGER NOT NULL, edits INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(recording_id,user_id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS lines(id INTEGER PRIMARY KEY AUTOINCREMENT, recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, piece INTEGER NOT NULL DEFAULT 0, pos INTEGER NOT NULL DEFAULT 0, start_ms INTEGER NOT NULL, end_ms INTEGER NOT NULL, speaker TEXT NOT NULL DEFAULT '', text TEXT NOT NULL, times TEXT NOT NULL DEFAULT '', edited INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS marks(id INTEGER PRIMARY KEY AUTOINCREMENT, recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, at_ms INTEGER NOT NULL, label TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS pieces(id INTEGER PRIMARY KEY AUTOINCREMENT, recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, n INTEGER NOT NULL, from_ms INTEGER NOT NULL, to_ms INTEGER NOT NULL, state TEXT NOT NULL DEFAULT 'waiting', tries INTEGER NOT NULL DEFAULT 0, paid INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0, problem TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS notes(id INTEGER PRIMARY KEY AUTOINCREMENT, recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, title TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'other', by_hand INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'ready', problem TEXT NOT NULL DEFAULT '', created_by INTEGER NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS sections(id INTEGER PRIMARY KEY AUTOINCREMENT, note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE, n INTEGER NOT NULL, title TEXT NOT NULL, hint TEXT NOT NULL DEFAULT '', rule TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS items(id INTEGER PRIMARY KEY AUTOINCREMENT, section_id INTEGER NOT NULL REFERENCES sections(id) ON DELETE CASCADE, recording_id INTEGER NOT NULL, n INTEGER NOT NULL DEFAULT 0, text TEXT NOT NULL, line_id INTEGER NOT NULL DEFAULT 0, at_ms INTEGER NOT NULL DEFAULT -1, made_by TEXT NOT NULL DEFAULT 'person');
CREATE TABLE IF NOT EXISTS shares(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, recording_id INTEGER NOT NULL REFERENCES recordings(id) ON DELETE CASCADE, note_id INTEGER REFERENCES notes(id) ON DELETE CASCADE, transcript INTEGER NOT NULL DEFAULT 0, sound INTEGER NOT NULL DEFAULT 0, label TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL UNIQUE, sealed TEXT NOT NULL, expires_at INTEGER NOT NULL, withdrawn_at INTEGER NOT NULL DEFAULT 0, opened INTEGER NOT NULL DEFAULT 0, last_opened INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS uploads(id INTEGER PRIMARY KEY AUTOINCREMENT, workspace_id INTEGER NOT NULL, user_id INTEGER NOT NULL, name TEXT NOT NULL, size INTEGER NOT NULL DEFAULT 0, got INTEGER NOT NULL DEFAULT 0, file TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'open', details TEXT NOT NULL DEFAULT '{}', recording_id INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS speech(workspace_id INTEGER PRIMARY KEY, base TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', token TEXT NOT NULL DEFAULT '', lang TEXT NOT NULL DEFAULT '', minutes INTEGER NOT NULL DEFAULT 5);
CREATE TABLE IF NOT EXISTS keeping(workspace_id INTEGER PRIMARY KEY, sound_days INTEGER NOT NULL DEFAULT 0, all_days INTEGER NOT NULL DEFAULT 0, holds INTEGER NOT NULL DEFAULT 1, starts_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ix_rec ON recordings(workspace_id,user_id,id);
CREATE INDEX IF NOT EXISTS ix_grants ON grants(user_id);
CREATE INDEX IF NOT EXISTS ix_lines ON lines(recording_id,start_ms,pos,id);
CREATE INDEX IF NOT EXISTS ix_marks ON marks(recording_id);
CREATE INDEX IF NOT EXISTS ix_pieces ON pieces(state,next_at);
CREATE INDEX IF NOT EXISTS ix_pieces2 ON pieces(recording_id);
CREATE INDEX IF NOT EXISTS ix_notes ON notes(recording_id);
CREATE INDEX IF NOT EXISTS ix_sections ON sections(note_id);
CREATE INDEX IF NOT EXISTS ix_items ON items(section_id);
CREATE INDEX IF NOT EXISTS ix_shares ON shares(recording_id);
CREATE INDEX IF NOT EXISTS ix_shares2 ON shares(note_id);
CREATE INDEX IF NOT EXISTS ix_uploads ON uploads(workspace_id,state);
CREATE VIRTUAL TABLE IF NOT EXISTS find USING fts5(text, tokenize='unicode61 remove_diacritics 2');
INSERT INTO find(find,rank) VALUES('secure-delete',1);
`

// the search index follows every change by itself, also when a deleted recording takes its lines with it
func indexed(table, col string, k int) string {
	return fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s_in AFTER INSERT ON %[1]s BEGIN INSERT INTO find(rowid,text) VALUES(new.id*4+%[3]d,new.%[2]s); END;
CREATE TRIGGER IF NOT EXISTS %[1]s_out AFTER DELETE ON %[1]s BEGIN DELETE FROM find WHERE rowid=old.id*4+%[3]d; END;
CREATE TRIGGER IF NOT EXISTS %[1]s_new AFTER UPDATE OF %[2]s ON %[1]s BEGIN UPDATE find SET text=new.%[2]s WHERE rowid=new.id*4+%[3]d; END;
`, table, col, k)
}

// Kinds are the occasions a recording or a template belongs to.
var Kinds = []string{"interview", "lecture", "sales call", "site visit", "meeting", "medical", "other"}

// Consents says how the people on a recording agreed.
var Consents = []string{"asked and agreed", "agreed in writing", "announced at the start", "only my own voice", "not clear yet"}

// Setup adds the modules to the platform.
func Setup(bg context.Context, a *platform.App) error {
	dir := filepath.Join(a.Cfg.DataDir, "media")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	s := &service{a: a, bg: bg, media: root, reading: make(chan struct{}, 2), filling: make(chan struct{}, 3), stop: map[int64][]context.CancelFunc{}}
	s.shared = connection{base: strings.TrimRight(os.Getenv("SPEECH_BASE_URL"), "/"), model: os.Getenv("SPEECH_MODEL"), key: os.Getenv("SPEECH_API_KEY"), private: true, minutes: 5}
	if _, err := a.DB.Exec(schema + indexed("lines", "text", 0) + indexed("marks", "label", 1) + indexed("items", "text", 2) + indexed("recordings", "title", 3)); err != nil {
		return err
	}
	// work that was running when the server stopped starts again
	_, _ = a.DB.Run("UPDATE pieces SET state='waiting' WHERE state='running'")
	_, _ = a.DB.Run("UPDATE notes SET state='failed',problem='The server was restarted. Please try again.' WHERE state='running'")
	if err := s.modules(); err != nil {
		return err
	}
	a.Dashboard, a.Starter, seeder = s.dashboard, s.starter, s
	s.libraryRoutes()
	s.uploadRoutes()
	s.lineRoutes()
	s.speechRoutes()
	s.noteRoutes()
	s.shareRoutes()
	s.keepRoutes()
	s.apiRoutes()
	for range 3 {
		a.Every(bg, 400*time.Millisecond, s.transcribeNext)
	}
	a.Every(bg, 10*time.Minute, func(context.Context) { s.sweep(platform.Now()) })
	return nil
}

func (s *service) modules() error {
	if err := s.a.AddResource(&platform.Resource{Key: "templates", Title: "Templates", Singular: "template", Order: "name",
		Desc: "Headings for the notes of one kind of occasion. The cue words behind a heading decide which sentences are collected under it.",
		Fields: []platform.Field{
			{Name: "name", Label: "Name", Type: "text", Required: true, List: true},
			{Name: "kind", Label: "Occasion", Type: "select", Options: Kinds, List: true, Default: "other"},
			{Name: "description", Label: "What it is for", Type: "text", List: true},
			{Name: "headings", Label: "Headings", Type: "textarea", Required: true, Help: "One heading a line. Add cue words after a colon and a question for the writer after a bar, for example: Budget: budget, price, cost | What can they spend? Instead of cue words you can use [summary], [questions], [tasks], [figures], [marks] or [names]."},
			{Name: "by_hand", Label: "Only filled in by hand", Type: "bool", Help: "Nothing is collected automatically. Medical templates are always filled in by hand."},
		},
		Check: func(_ *platform.Ctx, r Row) error {
			hs, err := Headings(r.S("headings"))
			if err != nil {
				return err
			}
			if len(hs) == 0 {
				return platform.UserError("Add at least one heading.")
			}
			if r.S("kind") == "medical" {
				r["by_hand"] = 1
			}
			return nil
		}}); err != nil {
		return err
	}
	return s.a.AddResource(&platform.Resource{Key: "terms", Title: "Word list", Singular: "word", Order: "word COLLATE NOCASE",
		Desc: "Names and terms as they should be written. The speech service receives them as a hint, and wrong spellings are corrected in new transcripts.",
		Fields: []platform.Field{
			{Name: "word", Label: "Correct spelling", Type: "text", Required: true, List: true},
			{Name: "heard", Label: "Often heard as", Type: "text", List: true, Help: "Wrong spellings, separated by commas"},
			{Name: "sort", Label: "Kind", Type: "select", Options: []string{"person", "organisation", "product", "place", "term"}, List: true, Default: "term"},
			{Name: "note", Label: "Note", Type: "text"},
		},
		Check: func(_ *platform.Ctx, r Row) error {
			if len([]rune(r.S("word"))) > 80 {
				return platform.UserError("Keep the word under 80 characters.")
			}
			for _, h := range splitList(r.S("heard")) {
				if len([]rune(h)) < 2 {
					return platform.UserError("A wrong spelling needs at least two characters.")
				}
			}
			if w := r.S("word"); correct(corrections([]Row{r}), w) != w {
				return platform.UserError("One of the wrong spellings is part of the correct one, so it would be replaced again and again.")
			}
			return nil
		}})
}

func splitList(s string) []string {
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *service) model(ws Row) agent.Model {
	t := .2
	m := agent.Model{Base: s.a.Cfg.LLMBase, Name: s.a.Cfg.LLMModel, Key: s.a.Cfg.LLMKey, AllowPrivate: true}
	if ws.S("llm_base") != "" && ws.S("llm_model") != "" {
		m = agent.Model{Base: ws.S("llm_base"), Name: ws.S("llm_model"), Key: s.a.Open(ws.S("llm_key")), AllowPrivate: s.a.Cfg.AllowPrivateNet}
	}
	m.Temperature, m.MaxTokens = &t, 3000
	return m
}

// how much a person may do with a recording
const (
	reads = 1 + iota
	edits
	owns
)

// seen is the condition for recordings that a person may open: their own and those shared with them.
const seen = "r.workspace_id=? AND (r.user_id=? OR EXISTS(SELECT 1 FROM grants g WHERE g.recording_id=r.id AND g.user_id IN(0,?)))"

func seenBy(c *platform.Ctx) []any { return []any{c.WSID(), c.UID(), c.UID()} }

const recCols = "r.id,r.workspace_id,r.user_id,r.title,r.kind,r.source,r.held_on,r.place,r.folder_id,r.consent,r.consent_note,r.file,r.type,r.bytes,r.ms,r.damaged,r.lang,r.state,r.problem,r.run,r.timed,r.edited,r.hold,r.delete_on,r.sound_deleted_at,r.created_at,r.updated_at,r.peaks IS NOT NULL AS has_peaks"

// recording loads a recording when the person may do this much with it. Everything else looks as if it did not exist.
func (s *service) recording(c *platform.Ctx, id int64, need int) (Row, error) {
	r, err := s.a.DB.One("SELECT "+recCols+",u.name AS person,(SELECT MAX(edits) FROM grants g WHERE g.recording_id=r.id AND g.user_id IN(0,?)) AS edits FROM recordings r LEFT JOIN users u ON u.id=r.user_id WHERE r.id=? AND "+seen, append([]any{c.UID(), id}, seenBy(c)...)...)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, platform.ErrNotFound
	}
	may := reads
	if r.I("user_id") == c.UID() {
		may = owns
	} else if r.B("edits") && c.Can("editor") {
		may = edits
	}
	if may < need {
		return nil, platform.ErrForbidden
	}
	r["mine"], r["may_edit"] = may == owns, may >= edits && c.Can("editor")
	return r, nil
}

func (s *service) tx(fn func(*sql.Tx) error) error {
	t, err := s.a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback() }()
	if err := fn(t); err != nil {
		return err
	}
	return t.Commit()
}

// answers wraps a handler for scripts: problems become a JSON object instead of a page.
func answers(h platform.Handler) platform.Handler {
	return func(c *platform.Ctx) error {
		err := h(c)
		var ue platform.UserError
		switch {
		case err == nil:
			return nil
		case errors.As(err, &ue):
			return c.JSON(422, Row{"error": ue.Error()})
		case errors.Is(err, platform.ErrNotFound):
			return c.JSON(404, Row{"error": "This recording does not exist any more."})
		case errors.Is(err, platform.ErrForbidden):
			return c.JSON(403, Row{"error": "You may not change this recording."})
		}
		slog.Error("request failed", "method", c.R.Method, "path", c.R.URL.Path, "err", err)
		return c.JSON(500, Row{"error": "Something went wrong. Please try again."})
	}
}

func wantsJSON(c *platform.Ctx) bool {
	return strings.Contains(c.R.Header.Get("Accept"), "application/json")
}

// done answers a form or a script after a change.
func done(c *platform.Ctx, to, msg string) error {
	if wantsJSON(c) {
		return c.JSON(200, Row{"ok": true})
	}
	return c.Go(to, msg)
}

func (s *service) tell(user int64, id int64) {
	s.a.Hub.Publish(fmt.Sprintf("user:%d", user), "recording", Row{"id": id})
}

func touch(db interface {
	Exec(string, ...any) (sql.Result, error)
}, id int64) {
	_, _ = db.Exec("UPDATE recordings SET updated_at=? WHERE id=?", platform.Now(), id)
}

// keyed gives out one lock for each number.
type keyed struct {
	mu sync.Mutex
	m  map[int64]bool
}

func (k *keyed) try(id int64) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.m == nil {
		k.m = map[int64]bool{}
	}
	if k.m[id] {
		return false
	}
	k.m[id] = true
	return true
}

func (k *keyed) free(id int64) { k.mu.Lock(); delete(k.m, id); k.mu.Unlock() }

// Clock writes milliseconds as 1:02:03 or 4:05.
func Clock(ms int64) string {
	t := max(0, ms) / 1000
	if t >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
	}
	return fmt.Sprintf("%d:%02d", t/60, t%60)
}

func bytesText(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%d KB", (n+999)/1000)
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func validDay(d string) bool { _, err := time.Parse("2006-01-02", d); return err == nil }
