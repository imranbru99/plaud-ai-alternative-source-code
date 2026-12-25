package app

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/media"
	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// Line is one stretch of speech.
type Line struct {
	Start, End int64 // milliseconds from the beginning of the recording
	Who, Text  string
	Times      [][2]int64 // start and end of every word, when the speech service reports them
}

const (
	maxLines = 20000
	maxText  = 4 << 20
	lineLen  = 4000
)

var (
	cueRe    = regexp.MustCompile(`^\s*(?:(\d{1,3}):)?(\d{1,2}):(\d{2})[.,](\d{1,3})\s*-->\s*(?:(\d{1,3}):)?(\d{1,2}):(\d{2})[.,](\d{1,3})`)
	voiceRe  = regexp.MustCompile(`(?i)<v(?:\.[^\s>]*)?\s+([^>]*)>`)
	markupRe = regexp.MustCompile(`</?[a-zA-Z][^<>]*>|<\d[\d:.]*>|\{\\[^}]*\}|</>`)
	labelRe  = regexp.MustCompile(`^([\p{L}\p{N}][\p{L}\p{N} .'’()-]{0,40}):\s+(\S.*)$`)
	stampRe  = regexp.MustCompile(`^[\[(]?(?:(\d{1,2}):)?(\d{1,2}):(\d{2})(?:[.,]\d{1,3})?[\])]?(?:\s+[-–]?\s*|$)`)
	entities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&nbsp;", " ", "&lrm;", "", "&rlm;", "", "&quot;", `"`, "&#39;", "'", "&amp;", "&")
)

// clean removes characters that have no place in a text and joins white space.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || r != '\n' && r != '\t' && r != '\r' && unicode.IsControl(r) || r == '\ufeff' || r >= '\u202a' && r <= '\u202e' {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func num(s string) int64 {
	n := int64(0)
	for _, r := range s {
		n = n*10 + int64(r-'0')
	}
	return n
}

func clockMs(h, m, sec, frac string) int64 {
	return (num(h)*3600+num(m)*60+num(sec))*1000 + num((frac + "000")[:3])
}

// ParseTranscript reads SRT, WebVTT or plain text and reports whether the lines carry times.
func ParseTranscript(src string) ([]Line, bool, error) {
	if len(src) > maxText {
		return nil, false, platform.UserError("The transcript is larger than 4 MB.")
	}
	if strings.Contains(src, "\x00") {
		return nil, false, platform.UserError("This is not a text file. Save it as UTF-8 text and try again.")
	}
	src = strings.TrimPrefix(strings.ToValidUTF8(src, ""), "\ufeff")
	rows := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(src), "\n")
	timed := strings.HasPrefix(src, "WEBVTT")
	for _, r := range rows {
		timed = timed || cueRe.MatchString(r)
	}
	var out []Line
	if timed {
		out = parseCues(rows)
	} else {
		out, timed = parsePlain(rows)
	}
	if len(out) == 0 {
		return nil, false, platform.UserError("No text was found.")
	}
	if len(out) > maxLines {
		return nil, false, platform.UserError("The transcript has more than 20,000 lines.")
	}
	if timed {
		sort.SliceStable(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	}
	return out, timed, nil
}

func parseCues(rows []string) []Line {
	out := []Line{}
	for i := 0; i < len(rows); i++ {
		m := cueRe.FindStringSubmatch(rows[i])
		if m == nil {
			continue
		}
		a, b := clockMs(m[1], m[2], m[3], m[4]), clockMs(m[5], m[6], m[7], m[8])
		text := []string{}
		for i+1 < len(rows) && strings.TrimSpace(rows[i+1]) != "" && !cueRe.MatchString(rows[i+1]) {
			i++
			text = append(text, rows[i])
		}
		// some programs leave out the empty line, so the number of the next cue ends up here
		if i+1 < len(rows) && cueRe.MatchString(rows[i+1]) && len(text) > 1 && strings.Trim(text[len(text)-1], "0123456789 ") == "" {
			text = text[:len(text)-1]
		}
		if a > media.MaxMs {
			continue
		}
		b = max(a, min(b, media.MaxMs))
		all, at, who := strings.Join(text, " "), 0, ""
		add := func(s string) {
			if t := clean(entities.Replace(markupRe.ReplaceAllString(s, ""))); t != "" {
				out = append(out, Line{Start: a, End: b, Who: name(entities.Replace(who)), Text: platform.Trunc(lineLen, t)})
			}
		}
		for _, v := range voiceRe.FindAllStringSubmatchIndex(all, -1) {
			add(all[at:v[0]])
			who, at = all[v[2]:v[3]], v[1]
		}
		add(all[at:])
	}
	return labels(out)
}

func name(s string) string { return platform.Trunc(60, clean(s)) }

// labels turns "Ada: Good morning" into a speaker and a text when enough lines look like that.
func labels(ls []Line) []Line {
	seen, total := map[string]int{}, 0
	split := func(l Line) (string, string) {
		if m := labelRe.FindStringSubmatch(l.Text); m != nil && l.Who == "" && len(strings.Fields(m[1])) <= 4 {
			return m[1], m[2]
		}
		return "", ""
	}
	for _, l := range ls {
		if who, _ := split(l); who != "" {
			seen[who]++
			total++
		}
	}
	for i, l := range ls {
		if who, text := split(l); who != "" && (seen[who] > 1 || total*2 > len(ls)) {
			ls[i].Who, ls[i].Text = name(who), text
		}
	}
	return ls
}

func parsePlain(rows []string) ([]Line, bool) {
	out, stamps, at := []Line{}, 0, int64(0)
	for _, r := range rows {
		if r = strings.TrimSpace(r); r == "" {
			continue
		}
		if m := stampRe.FindStringSubmatch(r); m != nil {
			if t := clockMs(m[1], m[2], m[3], ""); t <= media.MaxMs {
				at = t
				stamps++
				r = r[len(m[0]):]
			}
		}
		if r = clean(r); r != "" {
			out = append(out, Line{Start: at, End: at, Text: r})
		}
	}
	out = labels(out)
	timed, cut := stamps > 0 && stamps*2 >= len(out), []Line{}
	for i, l := range out {
		switch {
		case !timed:
			l.Start, l.End = 0, 0
		case i+1 < len(out):
			l.End = max(l.Start, out[i+1].Start)
		default:
			l.End = min(media.MaxMs, l.Start+int64(len([]rune(l.Text)))*65)
		}
		cut = append(cut, shorter(l)...)
	}
	return cut, timed
}

// shorter splits a long paragraph between sentences, so that every part has its own place.
func shorter(l Line) []Line {
	if len([]rune(l.Text)) <= 420 {
		return []Line{l}
	}
	parts, cur := []string{}, ""
	for _, s := range sentences(l.Text) {
		if cur != "" && len([]rune(cur))+len([]rune(s)) > 380 {
			parts, cur = append(parts, cur), ""
		}
		cur = strings.TrimSpace(cur + " " + s)
	}
	parts = append(parts, cur)
	out, all, at := []Line{}, int64(len(l.Text)), int64(0)
	for _, p := range parts {
		next := min(all, at+int64(len(p))+1)
		out = append(out, Line{Who: l.Who, Text: platform.Trunc(lineLen, p), Start: l.Start + (l.End-l.Start)*at/all, End: l.Start + (l.End-l.Start)*next/all})
		at = next
	}
	return out
}

// sentences splits a text after full stops, question marks and exclamation marks.
func sentences(s string) []string {
	out, start, rs := []string{}, 0, []rune(s)
	for i, r := range rs {
		last := i == len(rs)-1
		if !last && !(strings.ContainsRune(".?!…।", r) && unicode.IsSpace(rs[i+1]) || strings.ContainsRune("。？！", r)) {
			continue
		}
		if !last && r == '.' { // not after "Mr." or a single letter
			w := i
			for w > start && !unicode.IsSpace(rs[w-1]) {
				w--
			}
			if i-w <= 2 && unicode.IsUpper(rs[w]) {
				continue
			}
		}
		if t := strings.TrimSpace(string(rs[start : i+1])); t != "" {
			out = append(out, t)
		}
		start = i + 1
	}
	return out
}

func stamp(ms int64, sep string) string {
	ms = max(0, ms)
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3600000, ms/60000%60, ms/1000%60, sep, ms%1000)
}

// flat keeps a text from ending a cue or looking like a time line.
func flat(s string) string { return strings.ReplaceAll(clean(s), "-->", "→") }

var vttText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Export writes lines as srt, vtt or txt.
func Export(ls []Line, format string, timed bool) string {
	var b strings.Builder
	if format == "vtt" {
		b.WriteString("WEBVTT\n\n")
	}
	who := "\x00"
	for i, l := range ls {
		end := max(l.End, l.Start+1)
		switch format {
		case "srt":
			t := flat(l.Text)
			if l.Who != "" {
				t = flat(l.Who) + ": " + t
			}
			fmt.Fprintf(&b, "%d\r\n%s --> %s\r\n%s\r\n\r\n", i+1, stamp(l.Start, ","), stamp(end, ","), t)
		case "vtt":
			t := vttText.Replace(flat(l.Text))
			if l.Who != "" {
				t = "<v " + vttText.Replace(flat(l.Who)) + ">" + t
			}
			fmt.Fprintf(&b, "%s --> %s\n%s\n\n", stamp(l.Start, "."), stamp(end, "."), t)
		default:
			if l.Who != who {
				if i > 0 {
					b.WriteString("\n")
				}
				who = l.Who
			}
			if timed {
				b.WriteString("[" + stamp(l.Start, ".")[:8] + "] ")
			}
			if l.Who != "" {
				b.WriteString(l.Who + ": ")
			}
			b.WriteString(clean(l.Text) + "\n")
		}
	}
	return b.String()
}
