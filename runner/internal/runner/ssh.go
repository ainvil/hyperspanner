package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// For each SSH connection that comes through the server, the runner starts an sshd of its own (server/docs/protocol.md, "SSH connection to a machine").
// It speaks over a socket that the runner hands it, and reads neither ~/.ssh nor the settings of the machine's own sshd.

// sshdTimeout is how long an sshd has to greet. The server waits for ten seconds in all.
const sshdTimeout = 5 * time.Second

// sshdFolders are searched after the PATH, on which a user often lacks them. It is a variable for the tests, which build a runner that finds none.
var sshdFolders = "/usr/sbin:/usr/local/sbin"

var errNoSSHD = errors.New("it has no sshd. Install OpenSSH's server there, on Debian and Ubuntu with: sudo apt install openssh-server")

// sshScope stands for the session's ID in the name of the scope of an sshd.
// What the person has left running there stays in it after the connection.
func sshScope(id string) string { return id + ".ssh" }

// findSSHD returns a full path, without which sshd does not start.
func findSSHD() (string, error) {
	for _, folder := range filepath.SplitList(os.Getenv("PATH") + ":" + sshdFolders) {
		if path, err := exec.LookPath(filepath.Join(folder, "sshd")); err == nil && filepath.IsAbs(path) {
			return path, nil
		}
	}
	return "", errNoSSHD
}

// hostKey returns the path of the key by which an app knows this machine, and its public part. The first call makes the key, with the help of an empty folder.
func (r *Runner) hostKey(folder string) (path, public string, err error) {
	defer r.lock(sshScope("host"))()
	path = filepath.Join(r.StateDir, "ssh_host_key")
	b, err := os.ReadFile(path + ".pub")
	if errors.Is(err, os.ErrNotExist) {
		made := filepath.Join(folder, "host_key")
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", made).CombinedOutput(); err != nil {
			return "", "", fmt.Errorf("could not make a host key for SSH: %w: %s", err, tail(out))
		}
		// The public part comes last: if it is there, so is the other one.
		for _, end := range []string{"", ".pub"} {
			if b, err = os.ReadFile(made + end); err != nil {
				return "", "", err
			}
			if err = writeFile(path+end, b); err != nil {
				return "", "", err
			}
		}
	}
	return path, strings.TrimSpace(string(b)), err
}

// sshdSettings are all that the sshd reads. A file with the key of the person's app is in the folder.
func sshdSettings(folder, hostKey string) string {
	return `HostKey "` + hostKey + `"
AuthorizedKeysFile "` + filepath.Join(folder, "key") + `"
AuthenticationMethods publickey
# The folder is the runner's own, but one above it can be open to others.
StrictModes no
# PAM needs root.
UsePAM no
PermitUserRC no
PidFile none
LogLevel ERROR
Subsystem sftp internal-sftp
AcceptEnv LANG LC_*
# Without PAM, nothing else sets XDG_RUNTIME_DIR, which systemctl --user needs.
SetEnv "HOME=` + os.Getenv("HOME") + `" "XDG_RUNTIME_DIR=` + os.Getenv("XDG_RUNTIME_DIR") + `"
`
}

// startSSHD starts an sshd that lets in only whoever has this key, and returns its end of the connection.
// The hello is what the app gets first: a line of ours, and what the sshd has said so far.
func (r *Runner) startSSHD(key string) (conn net.Conn, hello []byte, err error) {
	program, err := findSSHD()
	if err != nil {
		return nil, nil, err
	}
	who, err := user.Current()
	if err != nil {
		return nil, nil, err
	}
	folder, err := os.MkdirTemp(os.Getenv("XDG_RUNTIME_DIR"), r.unitPrefix()+"-ssh-")
	if err != nil {
		return nil, nil, err
	}
	started := false
	defer func() {
		if !started {
			os.RemoveAll(folder)
		}
	}()
	hostKey, public, err := r.hostKey(folder)
	if err != nil {
		return nil, nil, err
	}
	settings := filepath.Join(folder, "sshd_config")
	if err := errors.Join(
		os.WriteFile(settings, []byte(sshdSettings(folder, hostKey)), 0o600),
		os.WriteFile(filepath.Join(folder, "key"), []byte(key+"\n"), 0o600),
	); err != nil {
		return nil, nil, err
	}
	conn, theirs, err := socketPair()
	if err != nil {
		return nil, nil, err
	}
	defer theirs.Close()

	_, id, _ := strings.Cut(filepath.Base(folder), "-ssh-")
	args := append(r.runInScope(r.scope(sshScope(id)), theOthersGoOn), endFirst...)
	args = append(args, program, "-i", "-e", "-f", settings)
	cmd := exec.Command(args[0], args[1:]...)
	var problem bytes.Buffer // it has no output of the person's programs
	cmd.Stdin, cmd.Stdout, cmd.Stderr = theirs, theirs, &problem
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		conn.Close()
		return nil, nil, err
	}
	started = true
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		defer os.RemoveAll(folder)
		cmd.Wait() // it also fails if a client has just left
		if text := tail(problem.Bytes()); text != "" {
			log.Printf("the sshd of a connection says: %s", text)
		}
	}()
	theirs.Close() // otherwise, the end of the sshd would not end the connection

	greeting := make([]byte, 1024)
	conn.SetReadDeadline(time.Now().Add(sshdTimeout))
	n, err := conn.Read(greeting)
	if err != nil {
		conn.Close()
		cmd.Process.Kill()
		<-ended
		return nil, nil, fmt.Errorf("its sshd did not start: %w: %s", err, tail(problem.Bytes()))
	}
	conn.SetReadDeadline(time.Time{})
	line, err := json.Marshal(map[string]string{"user": who.Username, "hostKey": public})
	if err != nil {
		panic(err) // two texts
	}
	return conn, append(append(line, '\n'), greeting[:n]...), nil
}

// socketPair returns the two ends of a connection: one for the runner, and one for a program that it starts.
func socketPair() (ours net.Conn, theirs *os.File, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	own, theirs := os.NewFile(uintptr(fds[0]), "ssh"), os.NewFile(uintptr(fds[1]), "sshd")
	defer own.Close()
	if ours, err = net.FileConn(own); err != nil {
		theirs.Close()
		return nil, nil, err
	}
	return ours, theirs, nil
}

// serveSSH joins the connection with this ID to a new sshd. If that does not work, it says so on the control connection.
// The machine stays awake until the connection ends.
func (r *Runner) serveSSH(ctx context.Context, s savedServer, control *wire.Conn, id, key string) {
	done, err := r.begin(need{Kind: "ssh"})
	var local net.Conn
	var hello []byte
	if err == nil {
		defer done()
		local, hello, err = r.startSSHD(key)
	}
	if err != nil {
		log.Printf("could not open an SSH connection: %v", err)
		control.WriteRecord(map[string]any{"t": "connect", "id": id, "asleep": errors.Is(err, errAsleep), "error": wire.ErrorText(err)})
		return
	}
	defer local.Close() // the sshd then ends the person's shell
	conn, err := dial(ctx, dialTimeout, s, "/api/runner/connect/"+url.PathEscape(id))
	if err != nil {
		log.Printf("could not open a connection for SSH: %v", err)
		return
	}
	defer keep(ctx, conn)()
	log.Print("an SSH connection begins")
	go func() {
		io.Copy(local, conn)
		local.Close()
	}()
	if _, err := conn.Write(hello); err == nil {
		io.Copy(conn, local)
	}
	log.Print("an SSH connection has ended")
}
