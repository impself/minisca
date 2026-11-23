package main

import (
	"log"
	"net/http"
)

func handler(w http.ResponseWriter, r *http.Request) {
	// ruleid: minisca.go.cwe532-log-raw-query
	log.Printf("%s %s %s", r.Method, r.URL.Path, r.URL.RawQuery)
	// ok: minisca.go.cwe532-log-raw-query
	log.Printf("%s %s", r.Method, r.URL.Path)

	// ruleid: minisca.go.cwe598-token-in-query
	_ = r.URL.Query().Get("token")
	// ok: minisca.go.cwe598-token-in-query
	_ = r.Header.Get("X-Edit-Token")
	// ok: minisca.go.cwe598-token-in-query
	_ = r.URL.Query().Get("page")
}
