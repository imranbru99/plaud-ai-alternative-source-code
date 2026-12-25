package app

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/imranbru99/plaud-ai-alternative-source-code/internal/platform"
)

// Heading is one section of a template.
type Heading struct{ Title, Hint, Rule string }

var special = []string{"summary", "questions", "tasks", "figures", "marks", "names"}

// Headings reads the headings of a template, one a line.
func Headings(s string) ([]Heading, error) {
	out := []Heading{}
	for _, row := range strings.Split(s, "\n") {
		l, hint, _ := strings.Cut(row, "|")
		t, rule, _ := strings.Cut(l, ":")
		if t = strings.TrimSpace(t); strings.HasSuffix(t, "]") && strings.Contains(t, "[") {
			i := strings.LastIndex(t, "[")
			w := strings.ToLower(clean(strings.Trim(t[i:], "[] ")))
			if !slices.Contains(special, w) {
				return nil, platform.UserError("[" + platform.Trunc(30, w) + "] is not known. Use summary, questions, tasks, figures, marks or names.")
			}
			rule, t = "["+w+"]", t[:i]
		}
		if t = clean(t); t == "" {
			if clean(row) != "" {
				return nil, platform.UserError("Every line needs a heading in front of the colon.")
			}
			continue
		}
		out = append(out, Heading{Title: platform.Trunc(120, t), Hint: platform.Trunc(300, clean(hint)), Rule: platform.Trunc(600, clean(rule))})
	}
	if len(out) > 30 {
		return nil, platform.UserError("Use at most 30 headings.")
	}
	return out, nil
}

// placed is a sentence with its place in the recording.
type placed struct {
	text  string
	line  int64
	at    int64
	order int
	words []string
}

// plain splits a text into lower-case words without punctuation.
func plain(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsNumber(r) && r != '\'' && r != '’'
	})
}

// place cuts lines into sentences and estimates where each one begins.
func place(rows []Row) []placed {
	out := []placed{}
	for _, r := range rows {
		text, at := r.S("text"), 0
		n := max(1, len([]rune(text)))
		for _, x := range sentences(text) {
			t := r.I("start_ms") + (r.I("end_ms")-r.I("start_ms"))*int64(min(at, n))/int64(n)
			out = append(out, placed{text: x, line: r.I("id"), at: t, order: len(out), words: plain(x)})
			at += len([]rune(x)) + 1
		}
	}
	return out
}

var (
	taskRe   = regexp.MustCompile(`(?i)\b(i['’]ll|we['’]ll|you['’]ll|i will|we will|you will|(he|she|they) will|need to|needs to|have to|has to|must|let['’]s|please send|i can send|going to (send|call|order|write|check|book|ask|bring)|by (monday|tuesday|wednesday|thursday|friday|saturday|sunday|tomorrow|tonight|next week|the end of))\b`)
	figureRe = regexp.MustCompile(`(?i)[$€£¥]\s?\d|\b\d{2,}\b|\d\s?%|\b\d[\d.,]*\s?(percent|per cent|euros?|dollars?|pounds?|taka|k|kg|kilos?|grams?|tonnes?|m|cm|mm|km|metres?|meters?|litres?|liters?|square|degrees?|years?|months?|weeks?|days?|hours?|minutes?|people|pieces|o'clock|am|pm)\b|\b(january|february|march|april|june|july|august|september|october|november|december) \d`)
)

const perHeading = 8

// matches reports whether a sentence holds a cue word or a phrase. "price" also finds "prices" and "priced".
func matches(words []string, cue string) bool {
	want := plain(cue)
	for i := 0; len(want) > 0 && i+len(want) <= len(words); i++ {
		ok := true
		for k, w := range want {
			got := words[i+k]
			if got != w && !(len([]rune(w)) >= 4 && strings.HasPrefix(got, w) && len(got)-len(w) <= 3) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// collect picks the sentences that belong under a heading, in the order they were said.
func collect(ss []placed, rule string, marks []Row, terms []string) []placed {
	pick := func(fn func(placed) bool) []placed {
		out := []placed{}
		for _, x := range ss {
			if len(x.words) > 1 && len(out) < perHeading && fn(x) {
				out = append(out, x)
			}
		}
		return out
	}
	question := func(x placed) bool { return strings.HasSuffix(x.text, "?") || strings.HasSuffix(x.text, "？") }
	switch rule {
	case "":
		return nil
	case "[questions]":
		return pick(question)
	case "[tasks]":
		return pick(func(x placed) bool { return taskRe.MatchString(x.text) && !question(x) })
	case "[figures]":
		return pick(func(x placed) bool { return figureRe.MatchString(x.text) })
	case "[names]":
		used := map[string]bool{}
		return pick(func(x placed) bool {
			for _, t := range terms {
				if !used[t] && matches(x.words, t) {
					used[t] = true
					return true
				}
			}
			return false
		})
	case "[marks]":
		out := []placed{}
		for _, m := range marks {
			p, t := placed{at: m.I("at_ms")}, m.S("label")
			said := ""
			for _, x := range ss {
				if x.at <= m.I("at_ms")+500 {
					p.line, said = x.line, x.text
				}
			}
			if p.text = t; said != "" {
				if p.text = said; t != "" {
					p.text = t + ": " + said
				}
			}
			if p.text != "" {
				out = append(out, p)
			}
		}
		return out
	case "[summary]":
		return keySentences(ss)
	}
	cues := splitList(rule)
	return pick(func(x placed) bool {
		return slices.ContainsFunc(cues, func(c string) bool { return matches(x.words, c) })
	})
}

// keySentences finds the sentences that hold most of the words the recording keeps coming back to.
func keySentences(ss []placed) []placed {
	once := func(ws []string, fn func(string)) {
		here := map[string]bool{}
		for _, w := range ws {
			if len([]rune(w)) > 4 && !here[w] {
				here[w] = true
				fn(w)
			}
		}
	}
	seen := map[string]int{}
	for _, x := range ss {
		once(x.words, func(w string) { seen[w]++ })
	}
	type scored struct {
		placed
		n float64
	}
	all := []scored{}
	for _, x := range ss {
		if len(x.words) < 6 || strings.HasSuffix(x.text, "?") {
			continue
		}
		n := 0
		once(x.words, func(w string) {
			if c := seen[w]; c > 1 && c*3 < len(ss)+6 { // words that are everywhere say little
				n += c
			}
		})
		if n > 0 {
			all = append(all, scored{x, float64(n) / float64(12+len(x.words))})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].n > all[j].n })
	out := []placed{}
	for _, x := range all[:min(len(all), max(2, min(6, len(ss)/6)))] {
		out = append(out, x.placed)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}

// correction replaces wrong spellings from the word list.
type correction struct {
	re   *regexp.Regexp
	word string
}

func corrections(terms []Row) []correction {
	out := []correction{}
	for _, t := range terms {
		alts := []string{}
		for _, h := range splitList(t.S("heard")) {
			alts = append(alts, regexp.QuoteMeta(h))
		}
		if len(alts) == 0 {
			continue
		}
		sort.Slice(alts, func(i, j int) bool { return len(alts[i]) > len(alts[j]) })
		if re, err := regexp.Compile(`(?i)(^|[^\p{L}\p{N}])(?:` + strings.Join(alts, "|") + `)($|[^\p{L}\p{N}])`); err == nil {
			out = append(out, correction{re, "${1}" + strings.ReplaceAll(t.S("word"), "$", "$$") + "${2}"})
		}
	}
	return out
}

func correct(cs []correction, text string) string {
	for _, c := range cs {
		for range 2 { // two neighbours share one space
			text = c.re.ReplaceAllString(text, c.word)
		}
	}
	return text
}
