package wire

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	repoHost = regexp.MustCompile(`^[A-Za-z0-9\[][A-Za-z0-9._:\[\]-]*$`)
	repoUser = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	// sshRepo is the short form of an address for SSH, as in git@github.com:example/shop.git.
	// An address with two colons has git start a program.
	sshRepo = regexp.MustCompile(`^(?:[A-Za-z0-9_][A-Za-z0-9._-]*@)?[A-Za-z0-9][A-Za-z0-9._-]*:([^:].*)$`)

	errRepoAddress = errors.New("is not an address of a repo, such as https://github.com/example/shop.git or git@github.com:example/shop.git")
	errRepoSecret  = errors.New("has a login in it, which every machine of yours could read. Leave it out: git asks for it on the machine")
	errRepoFolder  = errors.New("does not end in a name that the repo's folder could have")
)

// RepoFolder returns the name of the folder that a repo with this address gets, as git names it.
// It refuses an address that git could not clone safely, and one with a login in it.
func RepoFolder(address string) (string, error) {
	if !validText(address, 1000) {
		return "", errRepoAddress
	}
	var path string
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil {
			return "", errRepoAddress // err has the address
		}
		_, password := u.User.Password()
		switch u.Scheme {
		case "https", "http":
			if u.User != nil { // a token can stand in place of the name
				return "", errRepoSecret
			}
		case "ssh":
			if password {
				return "", errRepoSecret
			}
			if u.User != nil && !repoUser.MatchString(u.User.Username()) {
				return "", errRepoAddress
			}
		default:
			return "", errRepoAddress
		}
		if !repoHost.MatchString(u.Host) || strings.ContainsAny(address, "?#") {
			return "", errRepoAddress
		}
		_, path, _ = strings.Cut(address[strings.Index(address, "://")+3:], "/") // as written, since git does not decode it here
	} else if short := sshRepo.FindStringSubmatch(address); short != nil {
		if path = short[1]; strings.Contains(path, "@") { // as in name:password@host:path
			return "", errRepoSecret
		}
	} else {
		return "", errRepoAddress
	}
	name := strings.TrimSuffix(strings.TrimRight(path, "/"), ".git")
	name = name[strings.LastIndex(name, "/")+1:]
	if !ValidName(name) || name == "." || name == ".." || strings.EqualFold(name, ".git") {
		return "", errRepoFolder
	}
	return name, nil
}
