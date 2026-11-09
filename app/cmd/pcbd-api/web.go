package main

import (
	"html/template"
	"net/http"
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

// stubTmpl is replaced by the real layout and templates in the next task.
var stubTmpl = template.Must(template.New("login").Parse(`<!doctype html><html lang="en"><body><main id="main"><h1>{{.Title}}</h1>` +
	`{{if .Errors}}<div id="error-summary" role="alert" tabindex="-1">{{range .Errors}}{{.Message}}{{end}}</div>{{end}}` +
	`{{with .Data}}<form method="post" action="/login"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="next" value="{{.Next}}">` +
	`<label for="f-username">Username</label><input id="f-username" name="username" value="{{.Username}}"><label for="f-password">Password</label><input id="f-password" name="password" type="password"></form>{{end}}` +
	`{{with .User}}<p id="who">{{.Org}}</p><form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"></form>{{end}}</main></body></html>`))

func (p *portal) render(w http.ResponseWriter, r *http.Request, code int, name string, pg page) {
	if pg.User != nil {
		pg.CSRF = pg.User.sess.CSRF
	}
	pg.Now = p.now().Unix()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = stubTmpl.Execute(w, pg)
}
