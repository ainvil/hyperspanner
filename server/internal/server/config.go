package server

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// Config is what the person who runs the server sets. The README lists the variables.
type Config struct {
	Version string
	Release string // the folder with the installers and their archives

	Listen      string   // the address and port to listen on
	Public      *url.URL // where browsers and apps reach the server
	Web         *url.URL // where the web addresses are, without the *. before its host, or nil if there are none
	DatabaseURL string

	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string

	Allowed []string // the `sub`s of the people who can sign in

	Backend     string // the program that creates and controls machines, or empty
	MaxMachines int    // that the server makes

	RemoteLogins string // the file with the logins for the remotes of people's repos, or empty

	Identity *identity // nil if the server gives out no signed identities

	NPMRegistry *url.URL // where the packages of plugins come from
}

// ReadConfig reads the environment through lookup, and fails if a variable is missing, other than the one for the web addresses, the two for the backend, the one for the identity, the one for the logins of remotes and the one for npm.
func ReadConfig(lookup func(string) (string, bool)) (Config, error) {
	var errs []error
	get := func(name string) string {
		value, _ := lookup(name)
		if value == "" {
			errs = append(errs, fmt.Errorf("%s is missing", name))
		}
		return value
	}
	address := func(name string) *url.URL {
		value := get(name)
		if value == "" {
			return nil
		}
		u, err := wire.ParseAddress(value)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
		return u
	}

	c := Config{
		Listen:       get("HYPERSPANNER_LISTEN"),
		Public:       address("HYPERSPANNER_PUBLIC_URL"),
		DatabaseURL:  get("HYPERSPANNER_DATABASE_URL"),
		ClientID:     get("HYPERSPANNER_OIDC_CLIENT_ID"),
		ClientSecret: get("HYPERSPANNER_OIDC_CLIENT_SECRET"),
	}
	if c.Public != nil {
		if strings.Trim(c.Public.Path, "/") != "" {
			errs = append(errs, errors.New("HYPERSPANNER_PUBLIC_URL cannot have a path"))
		}
		c.Public = &url.URL{Scheme: c.Public.Scheme, Host: c.Public.Host}
	}
	if web, _ := lookup("HYPERSPANNER_WEB_URL"); web != "" && c.Public != nil {
		var err error
		if c.Web, err = parseWebURL(web, c.Public); err != nil {
			errs = append(errs, fmt.Errorf("HYPERSPANNER_WEB_URL: %w", err))
		}
	}
	if address("HYPERSPANNER_OIDC_ISSUER") != nil {
		// As written, since it has to equal the provider's own text.
		c.Issuer, _ = lookup("HYPERSPANNER_OIDC_ISSUER")
	}
	if scopes := get("HYPERSPANNER_OIDC_SCOPES"); scopes != "" {
		c.Scopes = strings.Fields(scopes)
		if !slices.Contains(c.Scopes, "openid") {
			errs = append(errs, errors.New("HYPERSPANNER_OIDC_SCOPES has to contain openid"))
		}
	}
	allowed, ok := lookup("HYPERSPANNER_ALLOWED_SUBS")
	if !ok {
		errs = append(errs, errors.New("HYPERSPANNER_ALLOWED_SUBS is missing. It can be empty, and then nobody can sign in"))
	}
	for sub := range strings.SplitSeq(allowed, ",") {
		if sub = strings.TrimSpace(sub); sub != "" {
			c.Allowed = append(c.Allowed, sub)
		}
	}
	if program, _ := lookup("HYPERSPANNER_BACKEND"); program != "" {
		var err error
		if c.Backend, err = exec.LookPath(program); err != nil {
			errs = append(errs, fmt.Errorf("HYPERSPANNER_BACKEND: %w", err))
		}
	}
	c.MaxMachines = 10
	if most, _ := lookup("HYPERSPANNER_MAX_MACHINES"); most != "" {
		var err error
		if c.MaxMachines, err = strconv.Atoi(most); err != nil || c.MaxMachines < 0 {
			errs = append(errs, errors.New("HYPERSPANNER_MAX_MACHINES has to be a number, and not below 0"))
		}
	}
	if file, _ := lookup("HYPERSPANNER_IDENTITY_KEY_FILE"); file != "" && c.Public != nil {
		var err error
		if c.Identity, err = newIdentity(file, c.Public.String()); err != nil {
			errs = append(errs, fmt.Errorf("HYPERSPANNER_IDENTITY_KEY_FILE: %w", err))
		}
	}
	if file, _ := lookup("HYPERSPANNER_REMOTE_LOGINS_FILE"); file != "" {
		c.RemoteLogins = file
		if _, err := readLogins(file); err != nil {
			errs = append(errs, fmt.Errorf("HYPERSPANNER_REMOTE_LOGINS_FILE: %w", err))
		}
	}
	registry, _ := lookup("HYPERSPANNER_NPM_REGISTRY")
	if registry == "" {
		registry = "https://registry.npmjs.org"
	}
	var err error
	if c.NPMRegistry, err = wire.ParseAddress(registry); err != nil {
		errs = append(errs, fmt.Errorf("HYPERSPANNER_NPM_REGISTRY: %w", err))
	}
	return c, errors.Join(errs...)
}

var domain = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)*$`)

// parseWebURL reads an address such as https://*.apps.example.com, for a server that is at public.
func parseWebURL(value string, public *url.URL) (*url.URL, error) {
	scheme, host, ok := strings.Cut(value, "://*.")
	u, err := url.Parse(scheme + "://" + host)
	if !ok || err != nil || u.Host != host || !domain.MatchString(u.Hostname()) {
		return nil, errors.New("it has to be like https://*.apps.example.com")
	}
	// A cookie that only one address can set needs HTTPS. A browser on this computer also finds the names below localhost here.
	if u.Scheme != public.Scheme || u.Scheme == "http" && u.Hostname() != "localhost" && !strings.HasSuffix(u.Hostname(), ".localhost") {
		return nil, errors.New("it has to start with https:// as the server's own address does, or both have to be of this computer")
	}
	if strings.HasSuffix("."+strings.ToLower(public.Hostname()), "."+u.Hostname()) {
		return nil, errors.New("its domain contains the server's own address. Take one beside or below that, such as https://*.apps.example.com for https://hyperspanner.example.com")
	}
	// A browser leaves the usual port out of the origin that it names.
	if port := u.Port(); u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		u.Host = u.Hostname()
	}
	return u, nil
}
