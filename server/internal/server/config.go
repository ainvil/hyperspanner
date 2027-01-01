package server

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// Config is what the person who runs the server sets. The README lists the variables.
type Config struct {
	Version string

	Listen      string   // the address and port to listen on
	Public      *url.URL // where browsers and apps reach the server
	DatabaseURL string

	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string

	Allowed []string // the `sub`s of the people who can sign in
}

// ReadConfig reads the environment through lookup, and fails if a variable is missing.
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
		u, err := url.Parse(value)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
			errs = append(errs, fmt.Errorf("%s has to be an https:// address, or an http:// one of this computer", name))
			return nil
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
	return c, errors.Join(errs...)
}

func isLoopback(host string) bool {
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || err == nil && ip.IsLoopback()
}
