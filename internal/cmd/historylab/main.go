// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// historylab serves a private lab home for TestServiceHistorySurvivesAnUpgradeAndADowngrade: the
// service as `jevons serve` opens it, with its four databases in files, and without what serve does
// to the Mac around it (the keychain, the sleep assertion, the usage and machine readings).
//
// `make service-history-lab OLD=...` builds it from this checkout and, laid over the older one,
// from that, so it uses only what both have.
package main

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

func main() {
	s, err := service.Open(os.Getenv("JEVONS_HOME"))
	if err != nil {
		log.Fatal(err)
	}
	if _, err := s.StartNotices(); err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("READY", ln.Addr())
	log.Fatal((&http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second}).Serve(ln))
}
