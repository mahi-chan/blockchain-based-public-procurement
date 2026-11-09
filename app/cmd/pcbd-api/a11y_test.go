package main

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func walk(n *html.Node, f func(*html.Node)) {
	f(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, f)
	}
}

// pageProblems lists every accessibility and CSP-hygiene violation in an HTML page.
func pageProblems(body string) []string {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return []string{err.Error()}
	}
	var out []string
	bad := func(a ...any) { out = append(out, fmt.Sprintln(a...)) }
	labels, ids := map[string]bool{}, []string{}
	h1, prev, hasSummary, summaryAlert := 0, 0, false, false
	type formInfo struct {
		action string
		csrf   bool
	}
	var forms []*formInfo
	var cur *formInfo
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			for _, a := range n.Attr {
				if a.Key == "style" || strings.HasPrefix(a.Key, "on") {
					bad("forbidden attribute", a.Key, "on", n.Data)
				}
			}
			switch n.Data {
			case "html":
				if v, _ := attr(n, "lang"); v != "en" {
					bad(`<html lang="en"> required`)
				}
			case "style":
				bad("inline <style>")
			case "script":
				if _, ok := attr(n, "src"); !ok {
					bad("inline <script>")
				}
			case "img":
				if _, ok := attr(n, "alt"); !ok {
					bad("img without alt")
				}
			case "label":
				if v, ok := attr(n, "for"); ok {
					labels[v] = true
				}
			case "input", "select", "textarea":
				typ, _ := attr(n, "type")
				if n.Data == "input" && typ == "hidden" {
					if name, _ := attr(n, "name"); name == "csrf" && cur != nil {
						cur.csrf = true
					}
				} else if typ != "submit" && typ != "button" && typ != "image" {
					id, ok := attr(n, "id")
					if !ok {
						bad("form control without id")
					}
					ids = append(ids, id)
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				lvl := int(n.Data[1] - '0')
				if lvl == 1 {
					h1++
				}
				if lvl > prev+1 {
					bad("heading level skipped at", n.Data)
				}
				prev = lvl
			case "form":
				if m, _ := attr(n, "method"); strings.EqualFold(m, "post") {
					a, _ := attr(n, "action")
					cur = &formInfo{action: a}
					forms = append(forms, cur)
				}
			case "div":
				if id, _ := attr(n, "id"); id == "error-summary" {
					hasSummary = true
					summaryAlert = func() bool { r, _ := attr(n, "role"); return r == "alert" }()
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
		if n.Type == html.ElementNode && n.Data == "form" {
			cur = nil
		}
	}
	visit(doc)
	if h1 != 1 {
		bad("want exactly one h1")
	}
	for _, id := range ids {
		if !labels[id] {
			bad("control without a matching label:", id)
		}
	}
	for _, f := range forms {
		if !f.csrf && f.action != "/login" {
			bad("post form without csrf field:", f.action)
		}
	}
	if hasSummary && !summaryAlert {
		bad("error summary without role=alert")
	}
	return out
}

func checkPage(t *testing.T, body string) {
	t.Helper()
	if p := pageProblems(body); len(p) > 0 {
		t.Errorf("page problems: %v", p)
	}
}
