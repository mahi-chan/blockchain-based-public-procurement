package main

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"time"
)

type fieldError struct{ Field, Message string }

type page struct {
	Title  string
	User   *user
	CSRF   string
	Errors []fieldError
	Notice string
	Data   any
	Now    int64
}

// fieldView is what the "textfield" template renders: one labelled input with its error message, if any.
type fieldView struct{ Name, Label, Type, Value, Err string }

func textField(errs []fieldError, name, label, value, typ string) fieldView {
	v := fieldView{Name: name, Label: label, Type: typ, Value: value}
	for _, e := range errs {
		if e.Field == name {
			v.Err = e.Message
			break
		}
	}
	return v
}

var dhaka = time.FixedZone("+06", 6*3600) // Bangladesh has no daylight saving time

func when(unix int64) string { return time.Unix(unix, 0).In(dhaka).Format("2 Jan 2006 15:04:05") }

var clockNow = time.Now // the countdown text is computed server-side; portal.js keeps it ticking

func countdownText(d time.Duration) string {
	s := int64(d.Round(time.Second) / time.Second)
	switch {
	case s <= 0:
		return "now"
	case s >= 3600:
		return fmt.Sprintf("in %d h %d min", s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("in %d min %d s", s/60, s%60)
	}
	return fmt.Sprintf("in %d s", s)
}

func countdown(unix int64) template.HTML {
	t := time.Unix(unix, 0)
	return template.HTML(fmt.Sprintf(`<time datetime="%s" data-countdown>%s</time>`, t.UTC().Format(time.RFC3339), countdownText(time.Until(t)))) // #nosec G203 -- built from integers only
}

func loadTemplates() (*template.Template, error) {
	return template.New("").Funcs(template.FuncMap{"when": when, "countdown": countdown, "field": textField}).ParseFS(uiEmbed, "web/templates/*.html")
}

func staticFS() fs.FS {
	sub, err := fs.Sub(uiEmbed, "web/static")
	if err != nil {
		panic(err) // embedded at build time
	}
	return sub
}

// render writes a page; the whole page is built first, so a template error is a clean 500, never half a page.
func (p *portal) render(w http.ResponseWriter, r *http.Request, code int, name string, pg page) {
	if pg.User != nil {
		pg.CSRF = pg.User.sess.CSRF
	}
	pg.Now = p.now().Unix()
	var buf bytes.Buffer
	if err := p.tmpl.ExecuteTemplate(&buf, name, pg); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "service temporarily unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = buf.WriteTo(w)
}

// fail renders a GOV.UK-style problem page; msg is plain text (the template escapes it).
func (p *portal) fail(w http.ResponseWriter, r *http.Request, u *user, code int, title, msg string) {
	p.render(w, r, code, "error", page{Title: title, User: u, Data: msg})
}
