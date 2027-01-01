// Command fake-login is a login provider for tests: whoever asks is signed in as whom they name.
// It speaks OIDC with the authorization code flow, and prints the address of its issuer on the first line.
// The page /auth asks for the `sub`, in a form with one field. A POST to the same address with `sub` answers it.
// A test can also send `claims`, a JSON object that replaces claims of the ID token.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"golang.org/x/oauth2"
)

type login struct {
	redirect, challenge string
	claims              map[string]any
}

func main() {
	clientID := flag.String("client-id", "hyperspanner", "")
	clientSecret := flag.String("client-secret", "", "")
	flag.Parse()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	issuer := "http://" + listener.Addr().String()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	discovery := &oidctest.Server{PublicKeys: []oidctest.PublicKey{{PublicKey: key.Public(), KeyID: "key", Algorithm: oidc.RS256}}}
	discovery.SetIssuer(issuer)

	var mu sync.Mutex
	logins := map[string]login{} // by code

	http.Handle("/", discovery)
	http.HandleFunc("GET /auth", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Fake login</title><form method="post"><label>sub <input name="sub" autofocus></label> <button>Sign in</button></form>`)
	})
	http.HandleFunc("POST /auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		redirect, err := url.Parse(q.Get("redirect_uri"))
		if err != nil || redirect.Hostname() != "127.0.0.1" || q.Get("client_id") != *clientID || q.Get("response_type") != "code" ||
			q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
			http.Error(w, "the request lacks something", http.StatusBadRequest)
			return
		}
		claims := map[string]any{
			"iss": issuer, "aud": *clientID, "sub": r.PostFormValue("sub"), "nonce": q.Get("nonce"),
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		}
		if replace := r.PostFormValue("claims"); replace != "" {
			other := map[string]any{}
			if err := json.Unmarshal([]byte(replace), &other); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			maps.Copy(claims, other)
		}
		code := rand.Text()
		mu.Lock()
		logins[code] = login{redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), claims: claims}
		mu.Unlock()
		redirect.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
		http.Redirect(w, r, redirect.String(), http.StatusSeeOther)
	})
	http.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		code := r.PostFormValue("code")
		mu.Lock()
		l, ok := logins[code]
		delete(logins, code)
		mu.Unlock()
		id, secret, _ := r.BasicAuth()
		if !ok || id != *clientID || secret != *clientSecret || r.PostFormValue("redirect_uri") != l.redirect ||
			oauth2.S256ChallengeFromVerifier(r.PostFormValue("code_verifier")) != l.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		claims, err := json.Marshal(l.claims)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"access_token": rand.Text(), "token_type": "Bearer", "expires_in": 3600,
			"id_token": oidctest.SignIDToken(key, "key", oidc.RS256, string(claims)),
		})
	})

	fmt.Println(issuer)
	log.Fatal(http.Serve(listener, nil))
}
