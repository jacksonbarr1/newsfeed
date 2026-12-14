package web

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// A small Markdown renderer for the built-in docs (docs/guide.md, CHANGELOG.md): our own
// trusted files, but everything is escaped anyway. Supports headings (with anchors),
// paragraphs, unordered/ordered lists (one nested level), fenced code, block quotes,
// tables, `code`, **bold**, and [links](url) to http(s), /paths and #anchors.

// Heading is one table-of-contents entry.
type Heading struct {
	Level int
	ID    string
	Text  string
}

var (
	reCode   = regexp.MustCompile("`([^`]+)`")
	reBold   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reLink   = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	reOL     = regexp.MustCompile(`^(\s*)\d+\.\s+(.*)$`)
	reUL     = regexp.MustCompile(`^(\s*)[-*]\s+(.*)$`)
	reSlug   = regexp.MustCompile(`[^a-z0-9]+`)
	reTblSep = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$`)
	reAnchor = regexp.MustCompile(`\s*\{#([a-z0-9-]+)\}\s*$`)
)

func slug(s string) string {
	return strings.Trim(reSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// inline renders inline markup of one line of text.
func inline(s string) string {
	// Protect code spans first so their content is not parsed further.
	var codes []string
	s = reCode.ReplaceAllStringFunc(s, func(m string) string {
		codes = append(codes, "<code>"+html.EscapeString(m[1:len(m)-1])+"</code>")
		return "\x00" + string(rune('0'+len(codes)-1)) + "\x00"
	})
	s = html.EscapeString(s)
	s = reBold.ReplaceAllString(s, "<strong>$1</strong>")
	s = reLink.ReplaceAllStringFunc(s, func(m string) string {
		p := reLink.FindStringSubmatch(m)
		u := html.UnescapeString(p[2])
		if !(strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "/") || strings.HasPrefix(u, "#")) {
			return p[1]
		}
		attrs := ""
		if strings.HasPrefix(u, "http") {
			attrs = ` target="_blank" rel="noopener noreferrer"`
		}
		return `<a href="` + html.EscapeString(u) + `"` + attrs + `>` + p[1] + `</a>`
	})
	for i, c := range codes {
		s = strings.Replace(s, "\x00"+string(rune('0'+i))+"\x00", c, 1)
	}
	return s
}

func cells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	// Split on | not inside a code span.
	var out []string
	var b strings.Builder
	inCode := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '`':
			inCode = !inCode
			b.WriteByte(c)
		case c == '\\' && i+1 < len(line) && line[i+1] == '|':
			b.WriteByte('|')
			i++
		case c == '|' && !inCode:
			out = append(out, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	return append(out, strings.TrimSpace(b.String()))
}

// renderMarkdown returns the HTML and the h2/h3 headings for a table of contents.
// idPrefix keeps anchors of several documents on one page apart.
func renderMarkdown(src, idPrefix string) (template.HTML, []Heading) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var b strings.Builder
	var toc []Heading
	var para []string
	used := map[string]int{}
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, " ")) + "</p>\n")
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			flush()
		case strings.HasPrefix(t, "```"):
			flush()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			b.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
		case strings.HasPrefix(t, "#"):
			flush()
			lvl := len(t) - len(strings.TrimLeft(t, "#"))
			if lvl > 4 {
				lvl = 4
			}
			text := strings.TrimSpace(t[lvl:])
			id := ""
			if m := reAnchor.FindStringSubmatch(text); m != nil {
				id, text = m[1], reAnchor.ReplaceAllString(text, "")
			} else {
				id = slug(text)
			}
			id = idPrefix + id
			if n := used[id]; n > 0 {
				used[id]++
				id = id + "-" + string(rune('0'+n))
			} else {
				used[id] = 1
			}
			tag := "h" + string(rune('0'+lvl))
			b.WriteString("<" + tag + ` id="` + id + `">` + inline(text) + ` <a class="anchor" href="#` + id + `">#</a></` + tag + ">\n")
			if lvl == 2 || lvl == 3 {
				toc = append(toc, Heading{lvl, id, text})
			}
		case strings.HasPrefix(t, ">"):
			flush()
			var q []string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">"); i++ {
				q = append(q, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
			}
			i--
			b.WriteString("<blockquote><p>" + inline(strings.Join(q, " ")) + "</p></blockquote>\n")
		case strings.HasPrefix(t, "|") && i+1 < len(lines) && reTblSep.MatchString(strings.TrimSpace(lines[i+1])):
			flush()
			b.WriteString(`<div class="scroll"><table class="grid"><thead><tr>`)
			for _, c := range cells(t) {
				b.WriteString("<th>" + inline(c) + "</th>")
			}
			b.WriteString("</tr></thead><tbody>\n")
			for i += 2; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				b.WriteString("<tr>")
				for _, c := range cells(lines[i]) {
					b.WriteString("<td>" + inline(c) + "</td>")
				}
				b.WriteString("</tr>\n")
			}
			i--
			b.WriteString("</tbody></table></div>\n")
		case reUL.MatchString(line) || reOL.MatchString(line):
			flush()
			i = renderList(&b, lines, i) - 1
		default:
			para = append(para, t)
		}
	}
	flush()
	return template.HTML(b.String()), toc
}

func isOrdered(l string) bool { return !reUL.MatchString(l) && reOL.MatchString(l) }

// renderList renders a list starting at lines[i] (with one nested level, indented 2+
// spaces deeper) and returns the index of the first line after it.
func renderList(b *strings.Builder, lines []string, i int) int {
	match := func(l string) (indent int, ordered bool, text string, ok bool) {
		if m := reUL.FindStringSubmatch(l); m != nil {
			return len(m[1]), false, m[2], true
		}
		if m := reOL.FindStringSubmatch(l); m != nil {
			return len(m[1]), true, m[2], true
		}
		return 0, false, "", false
	}
	base, ordered, _, _ := match(lines[i])
	tag := map[bool]string{true: "ol", false: "ul"}[ordered]
	b.WriteString("<" + tag + ">\n")
	open := false
	for i < len(lines) {
		l := lines[i]
		if strings.TrimSpace(l) == "" {
			// A blank line ends the list unless the next line continues it.
			if i+1 < len(lines) {
				if ind, ord, _, ok := match(lines[i+1]); ok && (ind > base || (ind == base && ord == ordered)) {
					i++
					continue
				}
			}
			break
		}
		ind, _, text, ok := match(l)
		switch {
		case ok && ind == base && isOrdered(l) != ordered:
			if open {
				b.WriteString("</li>\n")
			}
			b.WriteString("</" + tag + ">\n")
			return i
		case ok && ind == base:
			if open {
				b.WriteString("</li>\n")
			}
			b.WriteString("<li>" + inline(text))
			open = true
			i++
		case ok && ind > base:
			i = renderList(b, lines, i)
		case !ok && strings.HasPrefix(l, strings.Repeat(" ", base+2)):
			b.WriteString(" " + inline(strings.TrimSpace(l))) // continuation line
			i++
		default:
			if open {
				b.WriteString("</li>\n")
			}
			b.WriteString("</" + tag + ">\n")
			return i
		}
	}
	if open {
		b.WriteString("</li>\n")
	}
	b.WriteString("</" + tag + ">\n")
	return i
}
