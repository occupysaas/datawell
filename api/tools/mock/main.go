// Command mock answers the compatible API with made-up data, so that the web app and
// programs can be tried before the real operations exist. It remembers nothing.
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	log.SetFlags(0)
	address := flag.String("listen", "127.0.0.1:8099", "address to listen on")
	contract := flag.String("contract", "../compatible.json", "the API contract")
	flag.Parse()
	text, err := os.ReadFile(*contract)
	if err != nil {
		log.Fatal(err)
	}
	handler, err := newMock(text)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Made-up answers on http://%s. Any token is accepted.", *address)
	server := &http.Server{Addr: *address, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(server.ListenAndServe())
}
