// Command pdf runs the PDF module, or packages it.
//
//	pdf serve -core http://core:8080 -secrets /run/secrets -db-host postgres:5432 -db-name togavsu
//	pdf package -key signing.key -out pdf.signed.json
//
// serve starts raio-serverd (docs/contracts/serverd.md), supervises it (it is started
// again when it exits and stopped on shutdown), and serves the module. Secrets come from
// the Docker secrets the core hands the supervisor: togavsu_api_token,
// togavsu_webhook_secret, togavsu_db_role, togavsu_db_password and togavsu_db_schema.
//
// package builds the installable package with the core's own code
// (modulekit.BuildInstallable): it holds back each part package/pending.yaml lists that
// the pinned core refuses, runs the install checks on the rest, signs it with the base64
// Ed25519 seed in the key file and prints the PEM public key. It never makes or stores a
// key.
package main

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	pdf "github.com/CharitonMedia/togavsu-pdf"
	"github.com/CharitonMedia/togavsu-pdf/internal/bootstrap"
	"github.com/CharitonMedia/togavsu-pdf/internal/server"
	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// DefaultPayloadDir is where the image puts the engine payload (java, stirling.jar, qpdf,
// gs, ocrmypdf, node, the MCP bundle, typst, formbook and the bundled court packs under
// rules/data). The image also names it in RAIO_SERVERD_PAYLOAD_DIR, which wins.
const DefaultPayloadDir = "/usr/lib/togavsu-pdf/payload"

// payloadDir is the payload folder: the image's RAIO_SERVERD_PAYLOAD_DIR when it names
// one, else DefaultPayloadDir. A relative path is refused: raio-serverd resolves every
// tool under it.
func payloadDir(env string) (string, error) {
	if env == "" {
		return DefaultPayloadDir, nil
	}
	if !filepath.IsAbs(env) {
		return "", fmt.Errorf("RAIO_SERVERD_PAYLOAD_DIR must be an absolute path, not %q", env)
	}
	return filepath.Clean(env), nil
}

// packsDir is the bundled court packs folder: the -packs flag, else rules/data in the
// payload, where the image puts raio/packages/rules/data.
func packsDir(flagValue, payload string) string {
	if flagValue != "" {
		return flagValue
	}
	return filepath.Join(payload, "rules", "data")
}

var (
	zero = int(0)
	one  = zero + 1
)

func main() {
	log.SetFlags(zero)
	args := os.Args[one:]
	if len(args) < one {
		log.Fatal("usage: pdf serve|package [flags]")
	}
	switch args[zero] {
	case "serve":
		serve(args[one:])
	case "package":
		pack(args[one:])
	default:
		log.Fatalf("unknown command %q", args[zero])
	}
}

func secret(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		log.Fatalf("secret %s: %v", name, err)
	}
	return strings.TrimSpace(string(b))
}

func optional(dir, name, fallback string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return fallback
	}
	return strings.TrimSpace(string(b))
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", ":8080", "address to listen on")
	core := fs.String("core", "http://core:8080", "core base URL inside the stack")
	dir := fs.String("secrets", "/run/secrets", "directory of Docker secrets")
	host := fs.String("db-host", "postgres:5432", "Postgres host:port")
	name := fs.String("db-name", "togavsu", "database name")
	work := fs.String("work", server.DefaultWorkRoot, "the work folder (the manifest's container.data_dir)")
	defaultPayload, err := payloadDir(bootstrap.PayloadDirEnv())
	if err != nil {
		log.Fatal(err)
	}
	payload := fs.String("payload", defaultPayload, "the engine payload folder raio-serverd reads (default: RAIO_SERVERD_PAYLOAD_DIR, else "+DefaultPayloadDir+")")
	bin := fs.String("serverd", serverd.DefaultBinary, "the raio-serverd executable")
	packs := fs.String("packs", "", "the bundled court packs and packs.manifest.json (default: rules/data in the payload)")
	ui := fs.String("ui", server.DefaultUIDir, "the built RaioPDF app")
	_ = fs.Parse(args)
	schema := optional(*dir, "togavsu_db_schema", "mod_"+pdf.ID)
	u := url.URL{Scheme: "postgres", User: url.UserPassword(secret(*dir, "togavsu_db_role"), secret(*dir, "togavsu_db_password")),
		Host: *host, Path: "/" + *name, RawQuery: url.Values{"search_path": {schema}}.Encode()}
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		log.Fatal(err)
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	sup := serverd.Start(serverd.Options{Binary: *bin, WorkRoot: *work, PayloadDir: *payload, Limits: server.EngineEnv(), Log: logger})
	srv, err := server.New(server.Config{Core: *core, Token: secret(*dir, "togavsu_api_token"), WebhookSecret: secret(*dir, "togavsu_webhook_secret"),
		DB: db, Serverd: sup.Client(), WorkRoot: *work, PacksDir: packsDir(*packs, *payload), UIDir: *ui, Log: logger})
	if err != nil {
		sup.Stop()
		log.Fatal(err)
	}
	hs := &http.Server{Addr: *listen, Handler: srv.Handler()}
	stop := make(chan os.Signal, one)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		srv.Close()
		sup.Stop()
		log.Fatal(err)
	}
	logger.Printf("pdf listening on %s", *listen)
	err = serveUntil(hs, ln, stop)
	srv.Close()
	sup.Stop()
	if err != nil {
		log.Fatal(err)
	}
}

// serveUntil serves on ln until stop fires, then returns only once the requests in
// flight have finished (http.Server.Shutdown), so the caller stops the services they
// use (the server, raio-serverd) after them, not under them.
func serveUntil(hs *http.Server, ln net.Listener, stop <-chan os.Signal) error {
	shut := make(chan error, one)
	go func() {
		<-stop
		shut <- hs.Shutdown(context.Background())
	}()
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-shut
}

func pack(args []string) {
	fs := flag.NewFlagSet("package", flag.ExitOnError)
	keyFile := fs.String("key", "", "file holding the author's base64 Ed25519 signing seed")
	out := fs.String("out", pdf.ID+".signed.json", "signed package file to write")
	_ = fs.Parse(args)
	if *keyFile == "" {
		log.Fatal("package: -key is required")
	}
	text, err := os.ReadFile(*keyFile)
	if err != nil {
		log.Fatal(err)
	}
	priv, err := modulekit.ParseSeed(string(text))
	if err != nil {
		log.Fatal(err)
	}
	files, err := pdf.Files()
	if err != nil {
		log.Fatal(err)
	}
	signed, ip, err := modulekit.BuildInstallable(priv, files)
	if err != nil {
		log.Fatal(err)
	}
	for _, h := range ip.Held {
		fmt.Fprintln(os.Stderr, h.String())
	}
	for _, e := range ip.Unused {
		fmt.Fprintln(os.Stderr, "pending "+e.Part()+" ("+e.Core.String()+") holds nothing back: delete its entry in package/pending.yaml")
	}
	if err := os.WriteFile(*out, signed, os.FileMode(0o644+zero)); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s\n%s", *out, modulekit.PublicKeyPEM(priv.Public().(ed25519.PublicKey)))
}
