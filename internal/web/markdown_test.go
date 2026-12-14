package web

import (
	"strings"
	"testing"
)

func TestRenderMarkdown(t *testing.T) {
	src := "# Title\n\nSome **bold** and `a|b <x>` and [docs](#balance) and [ext](https://example.com) and [bad](javascript:alert(1)).\n" +
		"second line of the paragraph.\n\n" +
		"## Section budgets {#balance}\n\n" +
		"- one\n  continued\n- two\n  - nested\n- three\n\n" +
		"1. first\n2. second\n\n" +
		"> Note: <b>escaped</b>\n\n" +
		"| a | b |\n|---|---|\n| `x\\|y` | <i>z</i> |\n\n" +
		"```\n<script>alert(1)</script>\n```\n\n" +
		"### Sub\n"
	out, toc := renderMarkdown(src, "g-")
	h := string(out)
	for _, want := range []string{
		`<h1 id="g-title">Title`,
		`<strong>bold</strong>`,
		`<code>a|b &lt;x&gt;</code>`,
		`<a href="#balance">docs</a>`,
		`<a href="https://example.com" target="_blank" rel="noopener noreferrer">ext</a>`,
		`and bad).`, // unsafe link scheme dropped to plain text
		`second line of the paragraph.</p>`,
		`<h2 id="g-balance">Section budgets`,
		"<li>one continued</li>",
		"<li>two<ul>\n<li>nested</li>\n</ul>\n</li>",
		"<ol>\n<li>first</li>\n<li>second</li>\n</ol>",
		"<blockquote><p>Note: &lt;b&gt;escaped&lt;/b&gt;</p></blockquote>",
		"<th>a</th><th>b</th>",
		"<td><code>x|y</code></td><td>&lt;i&gt;z&lt;/i&gt;</td>",
		"<pre><code>&lt;script&gt;alert(1)&lt;/script&gt;</code></pre>",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("missing %q in:\n%s", want, h)
		}
	}
	if strings.Contains(h, "<script>") || strings.Contains(h, "javascript:") {
		t.Fatalf("unsafe output:\n%s", h)
	}
	if len(toc) != 2 || toc[0].ID != "g-balance" || toc[1].Level != 3 {
		t.Fatalf("toc: %+v", toc)
	}
}
