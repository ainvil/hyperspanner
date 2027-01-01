package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// The steps of the sign-in are in server/docs/protocol.md.

const maxName = 100

// attempt is a sign-in on its way through the login provider.
// The browser keeps it in a cookie, so that calls of the login page cost the server no memory.
type attempt struct {
	State     string `json:"state"`
	Nonce     string `json:"nonce"`
	Verifier  string `json:"verifier"` // of the server's PKCE pair towards the provider
	AppName   string `json:"name"`
	Challenge string `json:"challenge"` // of the app's PKCE pair
}

// login starts a sign-in, and sends the browser on to the login provider.
func (s *server) login(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.Join(strings.Fields(q.Get("name")), " ")
	challenge, err := base64.RawURLEncoding.DecodeString(q.Get("code_challenge"))
	if q.Has("port") {
		slog.Warn("refused a sign-in", "why", "the app is from before the hyperspanner:// address")
		showPage(w, http.StatusBadRequest, page{
			Title:   "This app is too old",
			Text:    "This server needs a newer version of the app. Run this command in a terminal to update the app, and then start the sign-in again.",
			Command: s.appInstallCommand(),
		})
		return
	}
	if !validName(name) {
		slog.Warn("refused a sign-in", "why", "the app's name is not valid")
		showPage(w, http.StatusBadRequest, page{
			Title: "This sign-in cannot start",
			Text:  "The app's name has to have 1 to 100 characters, and no invisible ones. By default, it is the name of your computer.",
		})
		return
	}
	if err != nil || len(challenge) != sha256.Size {
		slog.Warn("refused a sign-in", "why", "the code_challenge is not valid")
		showPage(w, http.StatusBadRequest, page{
			Title: "This sign-in cannot start",
			Text:  "The address of this page is not complete. Start the sign-in in the app again.",
		})
		return
	}
	p, err := s.oidcProvider(r.Context())
	if err != nil {
		s.showProviderError(w, err)
		return
	}
	a := attempt{
		State: newSecret(), Nonce: newSecret(), Verifier: oauth2.GenerateVerifier(),
		AppName: name, Challenge: q.Get("code_challenge"),
	}
	value, err := json.Marshal(a)
	if err != nil {
		panic(err) // it has only texts and a number
	}
	s.setCookie(w, base64.RawURLEncoding.EncodeToString(value), 600)
	http.Redirect(w, r, p.oauth.AuthCodeURL(a.State, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier)), http.StatusSeeOther)
}

// validName refuses what could make a name look like another one, such as marks that turn the direction of text.
func validName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= maxName &&
		!strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

// callback is where the login provider sends the browser back to.
// It asks an allowed person whether to sign in the app.
func (s *server) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a, ok := s.attempt(r)
	if !ok || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(a.State)) != 1 {
		slog.Warn("refused a sign-in", "why", "it did not start in this browser")
		showPage(w, http.StatusForbidden, signinEnded)
		return
	}
	if q.Get("code") == "" {
		slog.Warn("refused a sign-in", "why", "the login provider refused", "error", q.Get("error"))
		showPage(w, http.StatusForbidden, page{
			Title: "You are not signed in",
			Text:  "The login provider did not sign you in. Start the sign-in in the app again.",
		})
		return
	}
	sub, err := s.identify(r.Context(), a, q.Get("code"))
	if err != nil {
		s.showProviderError(w, err)
		return
	}
	if !s.allows(sub) {
		s.showNotAllowed(w, sub)
		return
	}
	secret := newSecret()
	err = s.store.addSignin(r.Context(), signin{sub: sub, appName: a.AppName, challenge: a.Challenge}, secret, a.State)
	if err != nil {
		showFault(w, err)
		return
	}
	showPage(w, http.StatusOK, page{
		Title:  "Sign in this app?",
		Text:   "An app asks to use this server as you. It can then run commands on all your machines. If you did not start this in the app just now, close this page.",
		App:    a.AppName,
		Sub:    sub,
		Secret: secret,
	})
}

// confirm takes the person's yes, and hands the app its code.
func (s *server) confirm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	sameSite := http.NewCrossOriginProtection()
	if err := sameSite.AddTrustedOrigin(s.Public.String()); err != nil {
		showFault(w, err)
		return
	}
	if err := sameSite.Check(r); err != nil {
		slog.Warn("refused a sign-in", "why", "the yes did not come from the server's own page", "error", err)
		showPage(w, http.StatusForbidden, signinEnded)
		return
	}
	a, ok := s.attempt(r)
	if !ok {
		slog.Warn("refused a sign-in", "why", "the yes came without the cookie of a sign-in")
		showPage(w, http.StatusForbidden, signinEnded)
		return
	}
	code := newSecret()
	err := s.store.confirmSignin(r.Context(), r.PostFormValue("secret"), a.State, code)
	if errors.Is(err, errNoSignin) {
		slog.Warn("refused a sign-in", "why", err)
		showPage(w, http.StatusForbidden, signinEnded)
		return
	}
	if err != nil {
		showFault(w, err)
		return
	}
	s.setCookie(w, "", -1)
	showPage(w, http.StatusOK, page{
		Title: "Go on in the app",
		Text:  "Your browser may ask whether to open Hyperspanner. Allow it, and then close this page.",
		Open:  template.URL(appAddress + url.QueryEscape(code)), // a template refuses the app's scheme otherwise
	})
}

// appAddress is where the app gets its code: the operating system hands it to the program on the person's computer that
// is installed for this scheme. A port on 127.0.0.1 would not do, since an editor can forward it from another machine,
// and anybody can open the login page with a PKCE pair of their own.
const appAddress = "hyperspanner://signin?code="

// exchange gives the app its token for the code and the verifier of its PKCE pair.
func (s *server) exchange(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Code     string `json:"code"`
		Verifier string `json:"code_verifier"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil || q.Code == "" || q.Verifier == "" {
		fail(w, refusedRequest)
		return
	}
	in, err := s.store.takeSignin(r.Context(), q.Code)
	if errors.Is(err, errNoSignin) {
		err = refusedCode
	}
	if err != nil {
		fail(w, err)
		return
	}
	// The code is used up by now, so nobody can try a second verifier.
	if subtle.ConstantTimeCompare([]byte(oauth2.S256ChallengeFromVerifier(q.Verifier)), []byte(in.challenge)) != 1 {
		fail(w, refusedCode)
		return
	}
	if !s.allows(in.sub) { // the list has changed since the callback
		fail(w, refusedPerson)
		return
	}
	token := newSecret()
	app, err := s.store.addApp(r.Context(), in.person, in.appName, token)
	if err != nil {
		fail(w, err)
		return
	}
	slog.Info("app added", "app", app.ID, "name", app.Name, "sub", in.sub)
	answer(w, http.StatusOK, map[string]any{"token": token, "app": app})
}

// provider is the login provider, with the server as its client.
type provider struct {
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// oidcProvider asks the provider for its addresses the first time, so that the server also starts while the provider is down.
func (s *server) oidcProvider(ctx context.Context) (*provider, error) {
	if p := s.provider.Load(); p != nil {
		return p, nil
	}
	found, err := oidc.NewProvider(oidc.ClientContext(ctx, providerClient), s.Issuer)
	if err != nil {
		return nil, err
	}
	p := &provider{
		oauth: &oauth2.Config{
			ClientID:     s.ClientID,
			ClientSecret: s.ClientSecret,
			Endpoint:     found.Endpoint(),
			RedirectURL:  s.Public.JoinPath("login/callback").String(),
			Scopes:       s.Scopes,
		},
		verifier: found.Verifier(&oidc.Config{ClientID: s.ClientID}),
	}
	s.provider.Store(p)
	return p, nil
}

var providerClient = &http.Client{Timeout: 10 * time.Second}

// identify exchanges the provider's code, and returns the person's `sub` from the ID token.
func (s *server) identify(ctx context.Context, a attempt, code string) (string, error) {
	p, err := s.oidcProvider(ctx)
	if err != nil {
		return "", err
	}
	tokens, err := p.oauth.Exchange(oidc.ClientContext(ctx, providerClient), code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return "", err
	}
	raw, ok := tokens.Extra("id_token").(string)
	if !ok {
		return "", errors.New("the login provider sent no ID token")
	}
	token, err := p.verifier.Verify(ctx, raw)
	if err != nil {
		return "", err
	}
	if subtle.ConstantTimeCompare([]byte(token.Nonce), []byte(a.Nonce)) != 1 {
		return "", errors.New("the ID token belongs to another sign-in")
	}
	return token.Subject, nil
}

// cookieName has the prefix with which a browser takes the cookie from this host alone, over HTTPS.
// Only a server on loopback does without HTTPS.
func (s *server) cookieName() string {
	if s.Public.Scheme == "https" {
		return "__Host-hyperspanner-signin"
	}
	return "hyperspanner-signin"
}

func (s *server) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName(), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.Public.Scheme == "https",
		SameSite: http.SameSiteLaxMode, // Strict would hide it from the callback, which the provider's page leads to
	})
}

func (s *server) attempt(r *http.Request) (a attempt, ok bool) {
	cookie, err := r.Cookie(s.cookieName())
	if err != nil {
		return a, false
	}
	value, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || json.Unmarshal(value, &a) != nil {
		return a, false
	}
	// The browser could have changed the name since the login page checked it.
	return a, a.State != "" && validName(a.AppName)
}
