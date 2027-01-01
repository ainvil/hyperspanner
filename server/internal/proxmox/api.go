package proxmox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// config is what the person who runs the server sets, as server/docs/deploy/proxmox.md lists it.
type config struct {
	url      string // of the API, with /api2/json
	token    string
	client   *http.Client
	node     string // where the template is, and where new machines run
	pool     string
	storage  string
	template int // the template's number
}

var validAPIToken = regexp.MustCompile(`^[^\s!=]+@[^\s!=]+![^\s!=]+=[0-9a-fA-F-]+$`)

func readConfig(getenv func(string) string) (config, error) {
	var errs []error
	get := func(name string) string {
		value := getenv(name)
		if value == "" {
			errs = append(errs, fmt.Errorf("%s is missing", name))
		}
		return value
	}
	c := config{
		token:   get("HYPERSPANNER_PROXMOX_TOKEN"),
		node:    get("HYPERSPANNER_PROXMOX_NODE"),
		pool:    get("HYPERSPANNER_PROXMOX_POOL"),
		storage: get("HYPERSPANNER_PROXMOX_STORAGE"),
	}
	if c.token != "" && !validAPIToken.MatchString(c.token) {
		errs = append(errs, errors.New("HYPERSPANNER_PROXMOX_TOKEN has to look like user@realm!name=secret"))
	}
	if address := get("HYPERSPANNER_PROXMOX_URL"); address != "" {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") != "" {
			errs = append(errs, errors.New("HYPERSPANNER_PROXMOX_URL has to look like https://proxmox.example.com:8006"))
		} else {
			c.url = "https://" + u.Host + "/api2/json"
		}
	}
	if template := get("HYPERSPANNER_PROXMOX_TEMPLATE"); template != "" {
		var err error
		if c.template, err = strconv.Atoi(template); err != nil {
			errs = append(errs, errors.New("HYPERSPANNER_PROXMOX_TEMPLATE has to be the template's number"))
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Without a file, the certificate has to come from an authority that the system knows.
	if file := getenv("HYPERSPANNER_PROXMOX_CA_FILE"); file != "" {
		roots := x509.NewCertPool()
		if pem, err := os.ReadFile(file); err != nil {
			errs = append(errs, fmt.Errorf("HYPERSPANNER_PROXMOX_CA_FILE: %w", err))
		} else if !roots.AppendCertsFromPEM(pem) {
			errs = append(errs, errors.New("HYPERSPANNER_PROXMOX_CA_FILE does not hold a certificate"))
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	}
	c.client = &http.Client{Transport: transport, Timeout: time.Minute}
	return c, errors.Join(errs...)
}

// apiError is an answer of Proxmox that says no.
type apiError struct {
	status int
	text   string
}

func (e *apiError) Error() string { return "Proxmox: " + e.text }

// call sends one request, and reads the data of the answer into data, unless that is nil.
func (c *config) call(ctx context.Context, method, path string, params url.Values, data any) error {
	address, body := c.url+path, ""
	if method == http.MethodPost || method == http.MethodPut {
		body = params.Encode()
	} else if len(params) > 0 {
		address += "?" + params.Encode()
	}
	r, err := http.NewRequestWithContext(ctx, method, address, strings.NewReader(body))
	if err != nil {
		return err
	}
	r.Header.Set("Authorization", "PVEAPIToken="+c.token)
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	var got struct {
		Data    json.RawMessage
		Message string
		Errors  map[string]string // by parameter
	}
	err = json.Unmarshal(text, &got)
	if resp.StatusCode != http.StatusOK {
		// Older versions give the reason in the status line only.
		why := strings.TrimSpace(got.Message)
		if why == "" {
			why = resp.Status
		}
		for _, name := range slices.Sorted(maps.Keys(got.Errors)) {
			why += fmt.Sprintf("; %s: %s", name, strings.TrimSpace(got.Errors[name]))
		}
		return &apiError{resp.StatusCode, fmt.Sprintf("%s (%s %s)", why, method, path)}
	}
	if err == nil && data != nil {
		err = json.Unmarshal(got.Data, data)
	}
	if err != nil {
		return fmt.Errorf("the answer of Proxmox to %s %s: %w", method, path, err)
	}
	return nil
}
