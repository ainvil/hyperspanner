package server

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// A machine and a plugin host can get a token that proves to another service, such as OpenBao, who they are (server/docs/identity.md).

// identityLasts is how long such a token is valid.
const identityLasts = 5 * time.Minute

const keysPath = "/.well-known/jwks.json"

// identity signs the tokens.
type identity struct {
	issuer string // the server's address
	signer jose.Signer
	keys   jose.JSONWebKeySet // the public key, for the services that check a token
}

// newIdentity reads the private key from a file. Its errors say nothing of the key.
func newIdentity(file, issuer string) (*identity, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("%s has no private key in the form PKCS #8", file)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok || key.N.BitLen() < 2048 {
		return nil, fmt.Errorf("the key in %s is not one of RSA with at least 2048 bits", file)
	}
	// Another key has another ID, so a service that kept the old one fetches the new one.
	print, err := (&jose.JSONWebKey{Key: key.Public()}).Thumbprint(crypto.SHA256)
	if err != nil {
		return nil, err
	}
	private := jose.JSONWebKey{Key: key, KeyID: base64.RawURLEncoding.EncodeToString(print), Algorithm: string(jose.RS256), Use: "sig"}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: private}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return nil, err
	}
	return &identity{issuer, signer, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{private.Public()}}}, nil
}

// identityClaims is what a token says.
type identityClaims struct {
	jwt.Claims
	// Owner is the ID of the machine's person. Another person can have a project with the same name, so a rule for a project needs both.
	Owner    string   `json:"owner,omitempty"`
	Projects []string `json:"projects,omitempty"` // the names of the projects on the machine
}

// identityOfMachine is the `sub` of a machine's tokens.
func identityOfMachine(id string) string { return "machine:" + id }

// identity is the `sub` of the tokens for all server parts of the person's plugins.
// It names the person, since the plugins of another person on this server are not theirs.
func (h pluginHost) identity() string { return "plugins:" + h.owner }

// giveIdentity answers with a token for the audience in the request.
// The claims have the subject, which the caller has proved to be, and what else the token says of it.
func (s *server) giveIdentity(w http.ResponseWriter, r *http.Request, claims identityClaims) {
	if s.Identity == nil {
		fail(w, refusedNoIdentity)
		return
	}
	var q struct{ Audience string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q); err != nil {
		fail(w, refusedRequest)
		return
	}
	if !wire.ValidAudience(q.Audience) {
		fail(w, refusedAudience)
		return
	}
	now := time.Now()
	claims.Issuer = s.Identity.issuer
	claims.Audience = jwt.Audience{q.Audience}
	claims.IssuedAt, claims.Expiry = jwt.NewNumericDate(now), jwt.NewNumericDate(now.Add(identityLasts))
	token, err := jwt.Signed(s.Identity.signer).Claims(claims).Serialize()
	if err != nil {
		fail(w, fmt.Errorf("could not sign a token: %w", err))
		return
	}
	slog.Info("identity given out", "subject", claims.Subject, "audience", q.Audience)
	answer(w, http.StatusOK, map[string]any{"token": token})
}

func (s *server) machineIdentity(w http.ResponseWriter, r *http.Request, m Machine) {
	projects, err := s.store.projectsOn(r.Context(), m.ID)
	if err != nil {
		fail(w, err)
		return
	}
	s.giveIdentity(w, r, identityClaims{Claims: jwt.Claims{Subject: identityOfMachine(m.ID)}, Owner: m.owner, Projects: projects})
}

// projectsOn returns the names of the projects on a machine.
func (s *store) projectsOn(ctx context.Context, machine string) ([]string, error) {
	rows, _ := s.db.Query(ctx, `SELECT name FROM project_machines WHERE machine = $1 ORDER BY name`, machine)
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s *server) pluginsIdentity(w http.ResponseWriter, r *http.Request, h pluginHost) {
	s.giveIdentity(w, r, identityClaims{Claims: jwt.Claims{Subject: h.identity()}})
}

// identityDiscovery says where the public key is, with the fields of OpenID Connect Discovery 1.0 that a service needs for that.
// It names no address for a sign-in, since nobody signs in with Hyperspanner elsewhere.
func (s *server) identityDiscovery(w http.ResponseWriter, _ *http.Request) {
	if s.Identity == nil {
		fail(w, refusedNoIdentity)
		return
	}
	answer(w, http.StatusOK, map[string]any{
		"issuer":                                s.Identity.issuer,
		"jwks_uri":                              s.Identity.issuer + keysPath,
		"response_types_supported":              []string{"id_token"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []jose.SignatureAlgorithm{jose.RS256},
	})
}

func (s *server) identityKeys(w http.ResponseWriter, _ *http.Request) {
	if s.Identity == nil {
		fail(w, refusedNoIdentity)
		return
	}
	answer(w, http.StatusOK, s.Identity.keys)
}
