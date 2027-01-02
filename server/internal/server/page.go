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
	Again   string // the address that starts over

	Secret string       // only on the page that asks the person
	Open   template.URL // only on the last page: the address that opens the app

	Waits bool // for a web server, whose page then takes the place of this one
}

var signinEnded = page{
	Title: "This sign-in has ended",
	Text:  "It took too long, or it began in another browser. Start the sign-in again.",
}

const style = `
:root { color-scheme: light dark; font: 16px/1.5 system-ui, sans-serif; color: light-dark(#17212b, #e3e9ef); background: light-dark(#ffffff, #171d26); }
main { max-width: 32rem; margin: 15vh auto 0; padding: 0 1.5rem; }
h1 { font-size: 1.5rem; }
dt { color: light-dark(#566472, #95a3b3); }
dd { margin: 0 0 1rem; overflow-wrap: anywhere; }
pre { overflow-x: auto; }
button, .button { font: inherit; padding: .5rem 1.25rem; border: 0; border-radius: 6px; color: light-dark(#ffffff, #0c2125); background: light-dark(#0a6570, #5cc0c9); cursor: pointer; }
.button { display: inline-block; text-decoration: none; }
.manage { max-width: 40rem; margin: 1.5rem auto 4rem; padding: 0 1rem; overflow-wrap: anywhere; }
.manage h1 { margin: 1rem 0; }
.manage h2 { font-size: 1.15rem; margin: 2rem 0 .5rem; }
.manage h3 { font-size: 1rem; margin: 1rem 0 0; }
.manage a:not(.button) { display: inline-block; padding: .4rem 0; color: light-dark(#0a6570, #5cc0c9); }
.manage pre { white-space: pre-wrap; padding: .75rem; border-radius: 6px; background: light-dark(#eef2f5, #222b36); }
.command { user-select: all; }
.manage > ul { list-style: none; padding: 0; }
.manage > ul:not(.links) > li { padding: .5rem 0; border-bottom: 1px solid light-dark(#d5dde4, #323d4a); }
.quiet { margin: 0; color: light-dark(#566472, #95a3b3); }
.warning { padding-left: .75rem; border-left: 3px solid light-dark(#b45309, #f0a94b); }
.danger { color: light-dark(#ffffff, #2a0d0b); background: light-dark(#b3261e, #f2958e); }
.buttons { display: flex; flex-wrap: wrap; gap: .75rem; }
.manage form { margin: 1rem 0; }
.buttons form { margin: 0; }
.manage label { display: block; margin: .75rem 0; }
input { font: inherit; }
input:not([type=radio]) { box-sizing: border-box; display: block; width: 100%; margin: .25rem 0 .75rem; padding: .5rem; border: 1px solid light-dark(#8a98a6, #66768a); border-radius: 6px; color: inherit; background: transparent; }
`

// waitScript looks every three seconds whether the web server answers, and only then loads the page again.
// Until then, it shows what the server says. It looks with fetch, since loading a page counts as use by the person and wakes a machine (web.go).
// It goes on if the server itself does not answer, also if a proxy in front of it then does. It has no comments, since the template would drop them and the hash would be wrong.
const waitScript = `
const look = async () => {
  try {
    const res = await fetch(location.href, { cache: "no-store", redirect: "manual" });
    const from = res.headers.get("` + answerFrom + `");
    if (from === "machine" || res.type === "opaqueredirect") return location.reload();
    if (from === "server") {
      const body = await res.text();
      const end = body.indexOf("\n");
      document.querySelector("h1").textContent = body.slice(0, end);
      document.getElementById("text").textContent = body.slice(end);
      if (res.status < 500) return document.getElementById("waits").remove();
    }
  } catch {}
  setTimeout(look, 3000);
};
setTimeout(look, 3000);
`

var pageTemplate = template.Must(template.New("").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<title>{{.Title}} – Hyperspanner</title>
<style>` + style + `</style>
<main>
<h1>{{.Title}}</h1>
<p id="text">{{.Text}}</p>
{{if .Waits}}<p id="waits">This page looks again every few seconds.</p>
<script>` + waitScript + `</script>{{end}}
{{with .Command}}<pre>{{.}}</pre>{{end}}
{{if or .App .Sub}}<dl>
{{with .App}}<dt>App</dt><dd>{{.}}</dd>{{end}}
{{with .Sub}}<dt>Your ID at the login provider (<code>sub</code>)</dt><dd><code>{{.}}</code></dd>{{end}}
</dl>{{end}}
{{with .Secret}}<form method="post" action="/login/confirm">
<input type="hidden" name="secret" value="{{.}}">
<button>Sign in this app</button>
</form>{{end}}
{{with .Again}}<p><a href="{{.}}">Try again</a></p>{{end}}
{{with .Open}}<p><a href="{{.}}">Open the app</a></p>{{end}}
</main>
</html>
`))

var styleHash, waitScriptHash = policyHash(style), policyHash(waitScript)

// policyHash names a style or a script in a page's policy, which then lets only this one in.
func policyHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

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
	pageHeaders(h, form)
	if p.Waits {
		h.Set("Content-Security-Policy", h.Get("Content-Security-Policy")+"; connect-src 'self'; script-src "+waitScriptHash)
	}
	w.WriteHeader(status)
	if err := pageTemplate.Execute(w, p); err != nil {
		slog.Error("could not send a page", "error", err)
	}
}

// pageHeaders sets what all pages have. The form is where the page's forms can go.
func pageHeaders(h http.Header, form string) {
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src "+styleHash+
		"; base-uri 'none'; frame-ancestors 'none'; form-action "+form)
	// The address of the callback has a code. With no-referrer, the form would lack its origin.
	h.Set("Referrer-Policy", "same-origin")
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
