// Package api serves the server's HTTP interface.
package api

import (
	"io"
	"net/http"
)

// Handler returns the handler for every address of the server.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "ok\n")
	})
	return mux
}
