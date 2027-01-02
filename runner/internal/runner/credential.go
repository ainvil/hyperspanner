package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

// Credential is a credential helper of git (https://git-scm.com/docs/gitcredentials), for the person's repo on the server.
// Git asks it for the login of an address. It gives the machine's key only for the address of the machine's server.
func Credential(stateDir, action string, in io.Reader, out io.Writer) error {
	if action != "get" { // git also says which login has worked and which has not
		return nil
	}
	asked := map[string]string{}
	for lines := bufio.NewScanner(in); lines.Scan() && lines.Text() != ""; {
		name, value, _ := strings.Cut(lines.Text(), "=")
		asked[name] = value
	}
	s, err := readServer(serverPath(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("this machine has not joined a server")
	}
	if err != nil {
		return err
	}
	server, err := url.Parse(s.Address)
	if err != nil {
		return err
	}
	if asked["protocol"] != server.Scheme || asked["host"] != server.Host {
		return nil // git goes on without this helper
	}
	_, err = fmt.Fprintf(out, "username=hyperspanner\npassword=%s\n", s.Key)
	return err
}
