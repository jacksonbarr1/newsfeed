package web

import (
	"html/template"
	"net/http"
	"sync"

	"github.com/jacksonbarr1/newsfeed"
)

type docsData struct {
	Guide, Changelog  template.HTML
	TOC, ChangelogTOC []Heading
}

var (
	docsOnce sync.Once
	docs     docsData
)

// docsPage serves the user guide and changelog, rendered once from the embedded Markdown.
func (s *Server) docsPage(w http.ResponseWriter, r *http.Request) {
	docsOnce.Do(func() {
		docs.Guide, docs.TOC = renderMarkdown(newsfeed.Guide, "")
		docs.Changelog, docs.ChangelogTOC = renderMarkdown(newsfeed.Changelog, "cl-")
	})
	s.render(w, r, "docs", 200, Page{Title: "docs", Nav: "docs", Data: docs})
}
