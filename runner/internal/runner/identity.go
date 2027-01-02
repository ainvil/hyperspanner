package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/ainvil/hyperspanner/internal/wire"
)

// Identity returns a token of the server that proves to the audience which machine this is.
// It uses the key of the runner, which every program of this user can read, and does not need the runner to run.
func Identity(stateDir, audience string) (token string, err error) {
	s, err := readServer(serverPath(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return "", errors.New("this machine has not joined a server")
	}
	if err != nil {
		return "", err
	}
	return askIdentity(context.Background(), s, "/api/runner/identity", audience)
}

func askIdentity(ctx context.Context, s savedServer, path, audience string) (token string, err error) {
	body, err := json.Marshal(map[string]string{"audience": audience})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, err := ask(ctx, s, http.MethodPost, path, "application/json", body)
	if err != nil {
		return "", fmt.Errorf("could not reach the server: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", wire.ReadRefusal(res)
	}
	var got struct{ Token string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&got); err != nil || got.Token == "" {
		return "", errors.New("the server's answer has no token")
	}
	return got.Token, nil
}
