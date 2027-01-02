package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// writeKey writes a new private key as `openssl genpkey` does.
func writeKey(t *testing.T, file string, bits int) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, bits)
	check(t, err)
	b, err := x509.MarshalPKCS8PrivateKey(key)
	check(t, err)
	check(t, os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), 0o600))
	return key
}

// openBao is a real one in Docker. It shares the network of this computer, so that it reaches the test's server.
type openBao struct {
	t         *testing.T
	url       string
	root      string
	container string
}

func newOpenBao(t *testing.T) *openBao {
	t.Helper()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	listen := free.Addr().String()
	free.Close()
	b := &openBao{t: t, url: "http://" + listen, root: rand.Text()}
	run := exec.Command("docker", "run", "--detach", "--rm", "--network", "host", "--env", "BAO_DEV_ROOT_TOKEN_ID", "--env", "BAO_DEV_LISTEN_ADDRESS="+listen,
		"openbao/openbao:2.7.4")
	run.Env = append(os.Environ(), "BAO_DEV_ROOT_TOKEN_ID="+b.root)
	run.Stderr = os.Stderr // Docker tells there that it downloads the image
	id, err := run.Output()
	check(t, err)
	b.container = strings.TrimSpace(string(id))
	t.Cleanup(func() { exec.Command("docker", "rm", "--force", "--volumes", b.container).Run() })
	eventually(t, 30*time.Second, "OpenBao is ready", func() bool {
		res, err := http.Get(b.url + "/v1/sys/health")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
	return b
}

// sh runs commands in the container, as its administrator.
func (b *openBao) sh(commands string) {
	b.t.Helper()
	cmd := exec.Command("docker", "exec", "--interactive", "--env", "BAO_ADDR="+b.url, "--env", "BAO_TOKEN", b.container, "sh", "-eu")
	cmd.Env, cmd.Stdin = append(os.Environ(), "BAO_TOKEN="+b.root), strings.NewReader(commands)
	if out, err := cmd.CombinedOutput(); err != nil {
		b.t.Fatalf("%v: %s\n%s", err, out, commands)
	}
}

// login returns OpenBao's own token, or why it refuses the login.
func (b *openBao) login(role, token string) (own, refusal string) {
	b.t.Helper()
	body, err := json.Marshal(map[string]string{"role": role, "jwt": token})
	check(b.t, err)
	req, err := http.NewRequest("POST", b.url+"/v1/auth/hyperspanner/login", bytes.NewReader(body))
	check(b.t, err)
	res := do(b.t, http.DefaultClient, req)
	var got struct {
		Auth struct {
			Token string `json:"client_token"`
		}
	}
	check(b.t, json.Unmarshal([]byte(res.body), &got))
	if res.StatusCode != http.StatusOK {
		return "", res.body
	}
	return got.Auth.Token, ""
}

// refuses checks that the login fails for a reason that has this text.
func (b *openBao) refuses(role, token, why string) {
	b.t.Helper()
	if own, refusal := b.login(role, token); own != "" || !strings.Contains(refusal, why) {
		b.t.Errorf("the login as %s has worked: %v. It should fail with %q and has %q", role, own != "", why, refusal)
	}
}

// reads returns the value of a secret, or the empty text if OpenBao refuses it.
func (b *openBao) reads(own, secret string) string {
	b.t.Helper()
	req, err := http.NewRequest("GET", b.url+"/v1/secret/data/"+secret, nil)
	check(b.t, err)
	req.Header.Set("X-Vault-Token", own)
	res := do(b.t, http.DefaultClient, req)
	if res.StatusCode == http.StatusForbidden {
		return ""
	}
	equal(b.t, res.StatusCode, http.StatusOK)
	var got struct {
		Data struct{ Data struct{ Token string } }
	}
	check(b.t, json.Unmarshal([]byte(res.body), &got))
	return got.Data.Data.Token
}

// installOn puts the programs of the docs' scripts where these look for them: the runner, and bao.
func (b *openBao) installOn(r *realRunner) {
	b.t.Helper()
	home := filepath.Dir(r.state)
	for path, text := range map[string]string{
		".local/bin/hyperspanner-runner": fmt.Sprintf(`exec %s "$@" --state-dir %s`, runnerProgram, r.state),
		"bin/bao":                        fmt.Sprintf(`exec docker exec --interactive --env BAO_TOKEN --env BAO_ADDR=%s %s bao "$@"`, b.url, b.container),
	} {
		path = filepath.Join(home, path)
		check(b.t, os.MkdirAll(filepath.Dir(path), 0o700))
		check(b.t, os.WriteFile(path, []byte("#!/bin/sh\n"+text+"\n"), 0o700))
	}
}

// docBlocks returns the blocks of code in server/docs/identity.md that have this text.
func docBlocks(t *testing.T, language, text string) (blocks []string) {
	t.Helper()
	b, err := os.ReadFile("../../docs/identity.md")
	check(t, err)
	for _, block := range regexp.MustCompile("(?s)\n```"+language+"\n(.*?\n)```").FindAllStringSubmatch(string(b), -1) {
		if strings.Contains(block[1], text) {
			blocks = append(blocks, block[1])
		}
	}
	return blocks
}

const (
	receiver  = "https://openbao.example.com"  // in the docs
	setsUp    = "bao write auth/hyperspanner/" // in the docs' blocks for the administrator of OpenBao
	asMachine = "/api/runner/identity"
	asPlugins = "/api/plugin-host/identity"
)

// askIdentity asks for a token as a runner or a plugin host does.
func (s *testServer) askIdentity(path, key, audience string) reply {
	s.t.Helper()
	body, err := json.Marshal(map[string]string{"audience": audience})
	check(s.t, err)
	return testApp{s: s, token: key}.call("POST", path, string(body))
}

func (s *testServer) identity(path, key, audience string) string {
	s.t.Helper()
	res := s.askIdentity(path, key, audience)
	equal(s.t, res.StatusCode, http.StatusOK)
	var got struct{ Token string }
	check(s.t, json.Unmarshal([]byte(res.body), &got))
	return got.Token
}

// identityCommand runs the command on a machine.
func (r *realRunner) identityCommand(audience string) (output string, err error) {
	cmd := exec.Command(runnerProgram, "identity", "--audience", audience, "--state-dir", r.state)
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestIdentity(t *testing.T) {
	file := filepath.Join(t.TempDir(), "identity.pem")
	key := writeKey(t, file, 2048)
	s := newServerWith(t, "ada,alan", map[string]string{"HYPERSPANNER_IDENTITY_KEY_FILE": file})
	bao := newOpenBao(t)
	app := s.signIn("ada", "Mac")
	devbox, runner := app.addMachine("devbox"), newRunner(t)
	if out, err := runner.identityCommand(receiver); err == nil || !strings.Contains(out, "has not joined a server") {
		t.Errorf("before it joins: %v, %s", err, out)
	}
	runner.mustJoin(devbox)
	other := app.addMachine("other").join()
	box := app.addMachine("box").join().connect()
	list := app.followPlugins()

	// The setup in the docs works, with the identities that the server's pages show.
	pages := s.openPages("ada")
	shown := func(path string) string {
		t.Helper()
		match := regexp.MustCompile(`the identity <code>([^<]+)</code>`).FindStringSubmatch(pages.open(path).body)
		if match == nil {
			t.Fatalf("the page %s has no identity", path)
		}
		return match[1]
	}
	setup := docBlocks(t, "sh", setsUp)
	equal(t, len(setup), 4) // the last one is for TestIdentityOfProjects
	ofMachine := func(name, id string) string {
		return strings.NewReplacer("machine:<ID>", shown("/machines/"+id), "devbox", name).Replace(setup[1])
	}
	bao.sh(strings.ReplaceAll(setup[0], "https://hyperspanner.example.com", s.url))
	bao.sh(ofMachine("devbox", devbox.id))
	bao.sh(ofMachine("other", other.id))
	bao.sh(strings.ReplaceAll(setup[2], "plugins:<ID>", shown("/plugin-host")))
	bao.sh("for name in devbox other plugins; do bao kv put secret/$name token=the-one-of-$name; done")

	// A program on the machine logs in, which is the example of a script start.
	home := filepath.Dir(runner.state)
	bao.installOn(runner)
	variables := filepath.Join(home, "variables")
	start := exec.Command("../../../runner/docs/examples/openbao/start")
	start.Env = append(runner.env, "HYPERSPANNER_ENV_FILE="+variables)
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("the example: %v\n%s", err, out)
	}
	b, err := os.ReadFile(variables)
	check(t, err)
	match := regexp.MustCompile(`(?m)^BAO_TOKEN=(.+)$`).FindSubmatch(b)
	if match == nil {
		t.Fatal("the example has set no BAO_TOKEN")
	}
	equal(t, bao.reads(string(match[1]), "devbox"), "the-one-of-devbox")
	equal(t, bao.reads(string(match[1]), "plugins"), "")

	// Another machine is refused, and gets its own secret.
	ofOther := s.identity(asMachine, other.key, receiver)
	bao.refuses("devbox", ofOther, "sub")
	own, refusal := bao.login("other", ofOther)
	equal(t, refusal, "")
	equal(t, bao.reads(own, "other"), "the-one-of-other")
	equal(t, bao.reads(own, "devbox"), "")

	// So is a server part. The one in the docs gets its secret.
	host := newPluginHost(s, s.pluginHostToken("ada"), "BAO="+bao.url)
	code := docBlocks(t, "ts", "identity(")
	equal(t, len(code), 1)
	inDocs := app.installs(box, "/docs", withServer("Docs", strings.ReplaceAll(code[0], "${OPENBAO}", bao.url)))
	tries := app.installs(box, "/tries", withServer("Tries", `import { identity } from "hyperspanner/program";
		export default async () => {
			const [mine, another] = await Promise.all([identity("`+receiver+`"), identity("https://another.example.com")]);
			for (const [role, jwt] of [["devbox", mine], ["plugins", another], ["plugins", mine]]) {
				const res = await fetch(process.env.BAO + "/v1/auth/hyperspanner/login", { method: "POST", body: JSON.stringify({ role, jwt }) });
				console.log(role, res.status);
			}
			for (const audience of ["", ["a list"], "x".repeat(70_000)]) await identity(audience as string).catch((error) => console.log(error.message));
		};`))
	for _, p := range []Plugin{inDocs, tries} {
		serverPart(t, list, p.ID, wire.ProgramRuns)
	}
	eventually(t, 10*time.Second, "the server part of the docs has its secret", func() bool {
		return strings.Contains(app.serverLog(inDocs), fmt.Sprintf("The secret has %d characters.", len("the-one-of-plugins")))
	})
	eventually(t, 10*time.Second, "the other server part has tried all", func() bool { return strings.Count(app.serverLog(tries), "\n") == 6 })
	equal(t, app.serverLog(tries), "devbox 400\nplugins 400\nplugins 200\n"+refusedAudience.Text+"\n"+strings.Repeat("The receiver of the token has to be a text of at most 1000 characters.\n", 2))

	// The server parts of another person on this server are not those of Ada.
	s.signIn("alan", "Mac")
	s.sql(`INSERT INTO plugin_hosts (owner, key_hash) SELECT id, $1 FROM people WHERE sub = 'alan'`, hash("alans-plugin-host"))
	ofAlan := s.identity(asPlugins, "alans-plugin-host", receiver)
	bao.refuses("plugins", ofAlan, "sub")

	// A token for another receiver, one with a changed name, and an old one.
	token, err := runner.identityCommand(receiver)
	check(t, err)
	if _, refusal := bao.login("devbox", token); refusal != "" {
		t.Fatalf("the command's token does not work: %s", refusal)
	}
	elsewhere, err := runner.identityCommand("https://another.example.com")
	check(t, err)
	bao.refuses("devbox", elsewhere, "aud")
	parts := strings.Split(token, ".")
	claims, err := base64.RawURLEncoding.DecodeString(parts[1])
	check(t, err)
	changed := bytes.Replace(claims, []byte(devbox.id), []byte(other.id), 1)
	equal(t, bytes.Equal(changed, claims), false)
	bao.refuses("other", parts[0]+"."+base64.RawURLEncoding.EncodeToString(changed)+"."+parts[2], "signature")
	var said jwt.Claims
	check(t, json.Unmarshal(claims, &said))
	equal(t, said.Issuer, s.url)
	equal(t, said.Expiry.Time().Sub(said.IssuedAt.Time()), 5*time.Minute)
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.RS256})
	check(t, err)
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: parsed.Headers[0].KeyID}}, nil)
	check(t, err)
	signedAgo := func(age time.Duration) string {
		t.Helper()
		old, then := said, time.Now().Add(-age)
		old.IssuedAt, old.Expiry = jwt.NewNumericDate(then), jwt.NewNumericDate(then.Add(identityLasts))
		signed, err := jwt.Signed(signer).Claims(old).Serialize()
		check(t, err)
		return signed
	}
	if _, refusal := bao.login("devbox", signedAgo(4*time.Minute)); refusal != "" {
		t.Errorf("a token that is four minutes old: %s", refusal)
	}
	bao.refuses("devbox", signedAgo(7*time.Minute), "expired") // OpenBao allows a minute for clocks that differ

	// The public addresses give out nothing of the private key.
	for path, want := range map[string]string{
		"/.well-known/openid-configuration": `{"id_token_signing_alg_values_supported":["RS256"],"issuer":"` + s.url + `","jwks_uri":"` + s.url + `/.well-known/jwks.json","response_types_supported":["id_token"],"subject_types_supported":["public"]}`,
		"/.well-known/jwks.json": fmt.Sprintf(`{"keys":[{"use":"sig","kty":"RSA","kid":"%s","alg":"RS256","n":"%s","e":"AQAB"}]}`,
			parsed.Headers[0].KeyID, base64.RawURLEncoding.EncodeToString(key.N.Bytes())),
	} {
		equal(t, strings.TrimSpace(get(t, http.DefaultClient, s.url+path).body), want)
	}

	// Each key works only at its own address.
	equal(t, s.askIdentity(asPlugins, other.key, receiver).refusedWith(), "unknown_key")
	equal(t, s.askIdentity(asMachine, "alans-plugin-host", receiver).refusedWith(), "unknown_key")
	for _, bad := range []string{"", "two\nlines", strings.Repeat("x", 1001)} {
		equal(t, s.askIdentity(asMachine, other.key, bad).refusedWith(), "bad_audience")
	}

	// A new key replaces the old one without a change in OpenBao.
	s.stop()
	writeKey(t, file, 2048)
	s.start()
	newer, err := runner.identityCommand(receiver)
	check(t, err)
	if _, refusal := bao.login("devbox", newer); refusal != "" {
		t.Errorf("with a new key: %s", refusal)
	}
	bao.refuses("devbox", token, "signature") // only now, since OpenBao keeps a public key until it sees a token of another one

	// A machine that the person has removed gets none.
	equal(t, app.call("DELETE", "/api/machines/"+devbox.id).StatusCode, http.StatusNoContent)
	if out, err := runner.identityCommand(receiver); err == nil || !strings.Contains(out, refusedMachineRemoved.Text) {
		t.Errorf("after the removal: %v, %s", err, out)
	}

	logs := s.log.String() + runner.log.String() + host.log.String()
	for _, secret := range []string{token, newer, elsewhere, ofOther, ofAlan, "PRIVATE KEY"} {
		if strings.Contains(logs, secret) {
			t.Error("a log has a token or the key")
		}
	}
}

func TestIdentityOfProjects(t *testing.T) {
	file := filepath.Join(t.TempDir(), "identity.pem")
	writeKey(t, file, 2048)
	s := newServerWith(t, "ada,alan", map[string]string{"HYPERSPANNER_IDENTITY_KEY_FILE": file})
	bao := newOpenBao(t)
	ada, alan := s.signIn("ada", "Mac"), s.signIn("alan", "Mac")
	first, second, ofAlan := ada.addMachine("first").join(), ada.addMachine("second"), alan.addMachine("box").join()
	project := `{"repos": ["https://example.com/repo"]}`
	g := first.git().clone()
	g.commit(map[string]string{"projects/blog/project.json": project, "projects/shop/project.json": project, "projects/shop-api/project.json": project})
	g.accepts(ada)
	g = ofAlan.git().clone()
	g.commit(map[string]string{"projects/shop/project.json": project})
	g.accepts(alan)
	place := func(app testApp, project, machine string) {
		t.Helper()
		equal(t, app.place(project, machine).StatusCode, http.StatusNoContent)
	}
	place(ada, "shop-api", first.id)
	place(ada, "blog", second.id)
	place(alan, "shop", ofAlan.id)

	// The rule in the docs, for two projects, with the owner's ID that the page of any machine shows.
	setup := docBlocks(t, "sh", setsUp)
	owner := regexp.MustCompile(`Its owner has the ID <code>([^<]+)</code>`).FindStringSubmatch(s.openPages("ada").open("/machines/" + first.id).body)
	if owner == nil {
		t.Fatal("the page of a machine does not show the ID of its owner")
	}
	bao.sh(strings.ReplaceAll(setup[0], "https://hyperspanner.example.com", s.url))
	for _, name := range []string{"shop", "blog"} {
		bao.sh(strings.NewReplacer("<ID>", owner[1], "shop", name).Replace(setup[3]))
		bao.sh("bao kv put secret/" + name + " token=the-one-of-" + name)
	}

	// The refusals are JSON, so their quotes have a backslash.
	const noProject = `claim \"projects\" does not match`
	bao.refuses("shop", s.identity(asMachine, first.key, receiver), noProject) // it has only shop-api
	place(ada, "shop", first.id)
	token := s.identity(asMachine, first.key, receiver) // names two projects
	own, refusal := bao.login("shop", token)
	equal(t, refusal, "")
	equal(t, bao.reads(own, "shop"), "the-one-of-shop")
	equal(t, bao.reads(own, "blog"), "")
	bao.refuses("blog", token, noProject)

	// The project of another person has the same name.
	bao.refuses("shop", s.identity(asMachine, ofAlan.key, receiver), `claim \"owner\" does not match`)

	// The project moves. Nobody changes a rule in OpenBao, and the script in the docs gets the secret on the new machine.
	equal(t, ada.takeOff("shop").StatusCode, http.StatusNoContent)
	place(ada, "shop", second.id)
	bao.refuses("shop", s.identity(asMachine, first.key, receiver), noProject)
	runner := newRunner(t)
	runner.mustJoin(second)
	bao.installOn(runner)
	scripts := docBlocks(t, "sh", "role=shop jwt=-")
	equal(t, len(scripts), 1)
	script := filepath.Join(t.TempDir(), "setup")
	check(t, os.WriteFile(script, []byte(scripts[0]), 0o700))
	run := exec.Command(script)
	run.Env = runner.env
	if out, err := run.CombinedOutput(); err != nil || len(out) > 0 {
		t.Fatalf("the script: %v\n%s", err, out)
	}
	saved := filepath.Join(filepath.Dir(runner.state), ".config", "shop", "token")
	b, err := os.ReadFile(saved)
	check(t, err)
	equal(t, strings.TrimSpace(string(b)), "the-one-of-shop")
	info, err := os.Stat(saved)
	check(t, err)
	equal(t, info.Mode().Perm(), 0o600)

	// A machine without a project has no such claim.
	equal(t, ada.takeOff("shop-api").StatusCode, http.StatusNoContent)
	bao.refuses("shop", s.identity(asMachine, first.key, receiver), `claim \"projects\" is missing`)
}

func TestNoIdentity(t *testing.T) {
	s := newServer(t, "ada")
	m, runner := s.signIn("ada", "Mac").addMachine("box"), newRunner(t)
	runner.mustJoin(m)
	if out, err := runner.identityCommand(receiver); err == nil || !strings.Contains(out, refusedNoIdentity.Text) {
		t.Errorf("%v, %s", err, out)
	}
	pages := s.openPages("ada")
	for _, path := range []string{"/machines/" + m.id, "/plugin-host"} {
		if strings.Contains(pages.open(path).body, "the identity") {
			t.Errorf("%s shows an identity", path)
		}
	}
}

func TestIdentityKey(t *testing.T) {
	dir := t.TempDir()
	good, small, curve, text := filepath.Join(dir, "good"), filepath.Join(dir, "small"), filepath.Join(dir, "curve"), filepath.Join(dir, "text")
	// The command of the docs.
	if out, err := exec.Command("openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", good).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := newIdentity(good, "https://hyperspanner.example"); err != nil {
		t.Error(err)
	}
	writeKey(t, small, 1024)
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	check(t, err)
	b, err := x509.MarshalPKCS8PrivateKey(ec)
	check(t, err)
	check(t, os.WriteFile(curve, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), 0o600))
	check(t, os.WriteFile(text, []byte("the-secret-text"), 0o600))
	for _, bad := range []string{small, curve, text, filepath.Join(dir, "missing")} {
		if _, err := newIdentity(bad, "https://hyperspanner.example"); err == nil || !strings.Contains(err.Error(), bad) || strings.Contains(err.Error(), "the-secret-text") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
