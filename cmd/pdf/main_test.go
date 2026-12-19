package main

import (
	"net"
	"net/http"
	"os"
	"sync"
	"syscall"
	"testing"
)

// On SIGTERM the server returns only after the requests in flight have finished, so the
// services they use are stopped after them; a server with no request in flight returns
// at once.
func TestServeUntilWaitsForRequestsInFlight(t *testing.T) {
	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}
	started := make(chan struct{})
	release := make(chan struct{})
	hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		record("request finished")
	})}
	shuttingDown := make(chan struct{})
	hs.RegisterOnShutdown(func() { close(shuttingDown) })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan os.Signal, 1)
	returned := make(chan error, 1)
	go func() {
		err := serveUntil(hs, ln, stop)
		record("returned")
		returned <- err
	}()
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err == nil {
			resp.Body.Close()
		}
	}()
	<-started
	stop <- syscall.SIGTERM
	<-shuttingDown
	close(release)
	if err := <-returned; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 || events[0] != "request finished" || events[1] != "returned" {
		t.Fatalf("events %v: want the request to finish before the server returns", events)
	}

	// Failure path: with nothing in flight it returns as soon as it is told to stop.
	idle := &http.Server{Handler: http.NotFoundHandler()}
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stop2 := make(chan os.Signal, 1)
	stop2 <- syscall.SIGTERM
	if err := serveUntil(idle, ln2, stop2); err != nil {
		t.Fatal(err)
	}
}
