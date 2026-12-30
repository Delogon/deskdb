// Command e2eidp serves the test identity provider of internal/testutil for
// the end-to-end checks in a browser (scripts/e2e.sh). It signs in whoever
// the flags name, at once, with a verified email. It is a test tool and is
// not part of the deskdb binary.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Delogon/deskdb/internal/testutil"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8098", "address to listen on")
	email := flag.String("email", "member@example.org", "verified email of the person signed in")
	name := flag.String("name", "Member", "name of the person signed in")
	subject := flag.String("subject", "e2e-member", "subject of the person signed in")
	redirect := flag.String("redirect", "", "callback address of the application, the only one the browser is sent back to")
	flag.Parse()

	p, stop, err := testutil.StartIdentityProvider(*addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2eidp:", err)
		os.Exit(1)
	}
	defer stop()
	p.RegisterRedirect(*redirect)
	p.SignIn(testutil.Person{Subject: *subject, Email: *email, EmailVerified: true, Name: *name})
	fmt.Printf("e2eidp: issuer=%s client_id=%s client_secret=%s\n", p.URL, p.ClientID, p.ClientSecret)

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)
	<-done
}
