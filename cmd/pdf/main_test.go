package main

import (
	"net"
	"net/http"
	"os"
	"strings"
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

// pdf serve reads the payload folder the module image names in RAIO_SERVERD_PAYLOAD_DIR
// (the Dockerfile sets /usr/lib/togavsu-pdf/payload) and finds the bundled court packs
// under it; a relative folder is refused.
func TestPayloadAndPacksFolders(t *testing.T) {
	if got, err := payloadDir(""); err != nil || got != "/usr/lib/togavsu-pdf/payload" {
		t.Fatalf("no env: %q %v", got, err)
	}
	if got, err := payloadDir("/srv/payload/"); err != nil || got != "/srv/payload" {
		t.Fatalf("env: %q %v", got, err)
	}
	if _, err := payloadDir("payload"); err == nil {
		t.Fatal("a relative payload folder was accepted")
	}
	if got := packsDir("", "/usr/lib/togavsu-pdf/payload"); got != "/usr/lib/togavsu-pdf/payload/rules/data" {
		t.Fatalf("packs default: %q", got)
	}
	if got := packsDir("/elsewhere", "/usr/lib/togavsu-pdf/payload"); got != "/elsewhere" {
		t.Fatalf("packs flag: %q", got)
	}
}

// The flags, port and health endpoint pdf serve has are the ones the Dockerfile and the
// container smoke test use (scripts/ci/container-smoke.sh, acceptance/containersmoke).
func TestServeMatchesTheImageAndSmokeTest(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	docker := read("../../Dockerfile")
	smoke := read("../../acceptance/containersmoke/smoke_test.go")
	self := read("main.go")
	for _, want := range []string{`ARG PAYLOAD=/usr/lib/togavsu-pdf/payload`, `RAIO_SERVERD_PAYLOAD_DIR=${PAYLOAD}`, `${PAYLOAD}/rules/data/`,
		`ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/pdf", "serve"]`, `EXPOSE 8080`, `/usr/local/bin/raio-serverd`, `/usr/share/togavsu-pdf/ui`} {
		if !strings.Contains(docker, want) {
			t.Errorf("the Dockerfile has no %s", want)
		}
	}
	for _, flag := range []string{"listen", "core", "secrets", "db-host", "db-name"} {
		if !strings.Contains(smoke, `"-`+flag+`"`) {
			t.Errorf("the smoke test doesn't pass -%s", flag)
		}
		if !strings.Contains(self, `fs.String("`+flag+`"`) {
			t.Errorf("pdf serve has no -%s flag", flag)
		}
	}
	if !strings.Contains(smoke, `"/healthz"`) || !strings.Contains(read("../../internal/server/server.go"), `"GET /healthz"`) || !strings.Contains(self, `":8080"`) {
		t.Error("the health endpoint or the port differ")
	}
}
