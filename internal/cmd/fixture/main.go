// Command fixture serves the test fixture routes on a local port. It is a
// development aid for smoke-testing the built binary and is never shipped.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/wazp/webdx/internal/testutil"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "listen address")
	flag.Parse()
	l, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprintf(os.Stdout, "http://%s\n", l.Addr())
	srv := &http.Server{Handler: testutil.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.Serve(l))
}
