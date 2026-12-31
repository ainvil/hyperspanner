package runner

import (
	"errors"
	"fmt"
	"io"
	"net"
)

// Connect joins in and out to the runner of the state folder, until the runner has ended the
// connection.
// After the end of in, that is no error.
func Connect(stateDir string, in io.Reader, out io.Writer) error {
	conn, err := net.Dial("unix", socketPath(stateDir))
	if err != nil {
		return fmt.Errorf("the runner does not answer: %w", err)
	}
	defer conn.Close()
	inEnded := make(chan struct{})
	go func() {
		io.Copy(conn, in)
		close(inEnded)
		conn.(*net.UnixConn).CloseWrite()
	}()
	if _, err := io.Copy(out, conn); err != nil {
		return err
	}
	select {
	case <-inEnded:
		return nil
	default:
		return errors.New("the runner ended the connection")
	}
}
