package server

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"log/slog"
	"net/http"
)

// page is what the person sees in the browser during a sign-in.
type page struct {
	Title string
	Text  string
	App   string
	Sub   string

	Command string // for the person to run

	Secret string       // only on the page that asks the person
	Open   template.URL // only on the last page: the address that opens the app
}

var signinEnded = page{
	Title: "This sign-in has ended",
	Text:  "It took too long, or it began in another browser. Start the sign-in in the app again.",
}

const style = `
:root { color-scheme: light dark; font: 16px/1.5 system-ui, sans-serif; color: light-dark(#17212b, #e3e9ef); background: light-dark(#ffffff, #171d26); }
main { max-width: 32rem; margin: 15vh auto 0; padding: 0 1.5rem; }
h1 { font-size: 1.5rem; }
dt { color: light-dark(#566472, #95a3b3); }
dd { margin: 0 0 1rem; overflow-wrap: anywhere; }
pre { overflow-x: auto; }
button { font: inherit; padding: .5rem 1.25rem; border: 0; border-radius: 6px; color: light-dark(#ffffff, #0c2125); background: light-dark(#0a6570, #5cc0c9); cursor: pointer; }
`

var pageTemplate = template.Must(template.New("").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<title>{{.Title}} – Hyperspanner</title>
<style>` + style + `</style>
<main>
<h1>{{.Title}}</h1>
<p>{{.Text}}</p>
{{with .Command}}<pre>{{.}}</pre>{{end}}
{{if or .App .Sub}}<dl>
{{with .App}}<dt>App</dt><dd>{{.}}</dd>{{end}}
{{with .Sub}}<dt>Your ID at the login provider (<code>sub</code>)</dt><dd><code>{{.}}</code></dd>{{end}}
</dl>{{end}}
{{with .Secret}}<form method="post" action="/login/confirm">
<input type="hidden" name="secret" value="{{.}}">
<button>Sign in this app</button>
</form>{{end}}
{{with .Open}}<p><a href="{{.}}">Open the app</a></p>{{end}}
</main>
</html>
`))

var styleHash = func() string {
	sum := sha256.Sum256([]byte(style))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

func showPage(w http.ResponseWriter, status int, p page) {
	form := "'none'"
	if p.Secret != "" {
		form = "'self'"
	}
	h := w.Header()
	if p.Open != "" {
		h.Set("Refresh", "0; url="+string(p.Open)) // not a redirect, which would leave the question on the screen
		h.Set("Cache-Control", "no-store")
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src "+styleHash+
		"; base-uri 'none'; frame-ancestors 'none'; form-action "+form)
	// The address of the callback has a code. With no-referrer, the form would lack its origin.
	h.Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	if err := pageTemplate.Execute(w, p); err != nil {
		slog.Error("could not send a page", "error", err)
	}
}

func (s *server) showNotAllowed(w http.ResponseWriter, sub string) {
	slog.Warn("refused a sign-in", "why", "the person is not on the list", "sub", sub)
	showPage(w, http.StatusForbidden, page{
		Title: "You are not on the list",
		Text:  "Only people on this server's list can sign in. To add you, whoever runs the server needs the ID below.",
		Sub:   sub,
	})
}

func (s *server) showProviderError(w http.ResponseWriter, err error) {
	slog.Error("a sign-in failed at the login provider", "error", err)
	showPage(w, http.StatusBadGateway, page{
		Title: "The sign-in did not work",
		Text:  "The server could not sign you in with the login provider. Its log says why.",
	})
}

func showFault(w http.ResponseWriter, err error) {
	slog.Error("a sign-in failed", "error", err)
	showPage(w, http.StatusInternalServerError, page{
		Title: "The sign-in did not work",
		Text:  "The server has a problem. Its log says more.",
	})
}
