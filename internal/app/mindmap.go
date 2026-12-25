package app

import (
	"fmt"
	"html/template"
	"strings"
)

// safeSVG marks a drawing of drawMap as markup. All texts in it are escaped there.
func safeSVG(s string) template.HTML { return template.HTML(s) }

var hues = []string{"#ff8a75", "#8fc7ff", "#e8c77a", "#9fd8a4", "#d4a8ef", "#79d2cf"}

// drawMap draws the headings of a note around the title of the recording.
func drawMap(title string, ss []Row, alone bool) string {
	const w, row, gap, leaf = 1360, 19, 14, 42
	type node struct {
		title []string
		items [][2]string // text and link
		rows  [][]string
		h     int
	}
	sides, heights := [2][]node{}, [2]int{}
	half := (len(ss) + 1) / 2
	for i, x := range ss {
		n := node{title: wrap(x.S("title"), 22, 3)}
		all := x["items"].([]Row)
		for k, it := range all {
			t := it.S("text")
			if k == 5 && len(all) > 6 {
				t = fmt.Sprintf("and %d more", len(all)-5)
			}
			href := ""
			if it.I("at_ms") >= 0 && !(k == 5 && len(all) > 6) {
				href = fmt.Sprintf("/app/recordings/%d?t=%d", it.I("recording_id"), it.I("at_ms"))
			}
			lines := wrap(t, leaf, 2)
			n.items, n.rows = append(n.items, [2]string{t, href}), append(n.rows, lines)
			n.h += len(lines)*row + 7
			if k == 5 && len(all) > 6 {
				break
			}
		}
		n.h = max(n.h, len(n.title)*row+18) + gap
		side := 0
		if i >= half {
			side = 1
		}
		sides[side] = append(sides[side], n)
		heights[side] += n.h
	}
	h := max(300, max(heights[0], heights[1])+40)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" class="map" role="img" aria-label="Map of the note" font-family="system-ui,'Segoe UI',Roboto,sans-serif" font-size="14">`, w, h)
	if alone {
		fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#23262b"/>`, w, h)
	}
	esc := template.HTMLEscapeString
	text := func(x, y int, anchor, fill, more string, ls []string) {
		for i, l := range ls {
			fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="%s" fill="%s"%s>%s</text>`, x, y+i*row, anchor, fill, more, esc(l))
		}
	}
	cx, cy, k := w/2, h/2, 0
	for side, ns := range sides {
		y, dir, anchor := (h-heights[side])/2, 1, "start"
		if side == 1 {
			dir, anchor = -1, "end"
		}
		for _, n := range ns {
			hue := hues[k%len(hues)]
			k++
			my, hx := y+(n.h-gap)/2, cx+dir*150
			fmt.Fprintf(&b, `<path d="M%d %d C%d %d %d %d %d %d" fill="none" stroke="%s" stroke-width="3"/>`, cx, cy, cx+dir*110, cy, cx+dir*80, my, hx, my, hue)
			box := len(n.title)*row + 12
			bx := hx
			if side == 1 {
				bx = hx - 170
			}
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="170" height="%d" rx="6" fill="%s"/>`, bx, my-box/2, box, hue)
			text(bx+85, my-box/2+20, "middle", "#1b1d21", ` font-weight="600"`, n.title)
			iy, ix := y+max(0, (n.h-gap-sumRows(n.rows, row))/2), hx+dir*192
			for i, ls := range n.rows {
				ih := len(ls)*row + 7
				fmt.Fprintf(&b, `<path d="M%d %d C%d %d %d %d %d %d" fill="none" stroke="%s" stroke-opacity=".55" stroke-width="1.5"/>`, hx+dir*170, my, hx+dir*182, my, hx+dir*176, iy+ih/2-1, hx+dir*188, iy+ih/2-1, hue)
				if l := n.items[i][1]; l != "" && !alone {
					fmt.Fprintf(&b, `<a href="%s">`, esc(l))
				}
				text(ix, iy+16, anchor, "#ecebe6", "", ls)
				if n.items[i][1] != "" && !alone {
					b.WriteString("</a>")
				}
				iy += ih
			}
			y += n.h
		}
	}
	ls := wrap(title, 20, 4)
	bh := len(ls)*22 + 28
	fmt.Fprintf(&b, `<rect x="%d" y="%d" width="208" height="%d" rx="8" fill="#fdfbf4"/>`, cx-104, cy-bh/2, bh)
	for i, l := range ls {
		fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="middle" fill="#1b1d21" font-size="17" font-weight="700">%s</text>`, cx, cy-bh/2+31+i*22, esc(l))
	}
	b.WriteString("</svg>")
	return b.String()
}

func sumRows(rs [][]string, row int) int {
	n := 0
	for _, r := range rs {
		n += len(r)*row + 7
	}
	return n
}
