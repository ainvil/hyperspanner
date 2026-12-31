// Command hyperspanner-server passes messages between the app and the
// machines. For now, it only answers a health check.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"

	"github.com/ainvil/hyperspanner/server/internal/api"
)

func main() {
	port := flag.String("port", "0", "port on 127.0.0.1; 0 picks a free one")
	flag.Parse()

	// The server has no login yet, so it listens on this machine only.
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", *port))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on http://%s", l.Addr())
	log.Fatal(http.Serve(l, api.Handler()))
}
