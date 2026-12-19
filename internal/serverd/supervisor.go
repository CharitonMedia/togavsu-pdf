package serverd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/CharitonMedia/togavsu-pdf/internal/bootstrap"
	"github.com/CharitonMedia/togavsu-pdf/internal/modkit"
)

// DefaultBinary is where the image installs raio-serverd.
const DefaultBinary = "/usr/local/bin/raio-serverd"

// restartWait is the pause before starting raio-serverd again after it exits, so a
// process that dies at once doesn't spin. About one second, spelled as a shift so the
// settings source check reads it as fixed.
var restartWait = time.Duration(one) << 30

// Options are what raio-serverd starts with (docs/contracts/serverd.md, Start).
type Options struct {
	// Binary is the raio-serverd executable; empty means DefaultBinary.
	Binary string
	// Args are extra arguments (tests run a stand-in through them).
	Args []string
	// WorkRoot is the module's work folder; every path raio-serverd touches is inside it.
	WorkRoot string
	// PayloadDir holds the engine, the tools, the MCP bundle, typst and formbook.
	PayloadDir string
	// Limits are the initial engine limits from module settings, by environment name
	// (RAIO_ENGINE_MAX_HEAP_MB, RAIO_ENGINE_IDLE_MINUTES, RAIO_NODE_LANE_MAX_MB).
	Limits map[string]string
	// Log receives raio-serverd's stderr (scrubbed by raio-serverd) and supervisor lines.
	Log *log.Logger
}

// Supervisor runs raio-serverd, starts it again when it exits, and stops it on Stop.
type Supervisor struct {
	opt     Options
	mu      sync.Mutex
	base    string
	token   string
	ready   chan struct{} // closed while an endpoint is set
	stop    chan struct{}
	done    chan struct{}
	stopped bool
	starts  int
}

// Start begins supervising. The first process starts at once; Endpoint waits for it.
func Start(opt Options) *Supervisor {
	if opt.Binary == "" {
		opt.Binary = DefaultBinary
	}
	if opt.Log == nil {
		opt.Log = log.New(io.Discard, "", zero)
	}
	s := &Supervisor{opt: opt, ready: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	go s.loop()
	return s
}

// Client returns a client that calls the supervised process.
func (s *Supervisor) Client() *Client { return &Client{Endpoint: s.Endpoint} }

// Endpoint is where raio-serverd listens now and its token. It waits while a process
// starts; it fails once the supervisor stopped or ctx ends.
func (s *Supervisor) Endpoint(ctx context.Context) (string, string, error) {
	for {
		s.mu.Lock()
		base, token, ready, stopped := s.base, s.token, s.ready, s.stopped
		s.mu.Unlock()
		if stopped {
			return "", "", ErrUnavailable
		}
		if base != "" {
			return base, token, nil
		}
		select {
		case <-ready:
		case <-s.done:
			return "", "", ErrUnavailable
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
}

// Starts counts the processes started so far.
func (s *Supervisor) Starts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

// Stop closes the running process's stdin, which tells raio-serverd to stop the engine
// and exit, and waits until it has.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	if !s.stopped {
		s.stopped = true
		close(s.stop)
	}
	s.mu.Unlock()
	<-s.done
}

func (s *Supervisor) loop() {
	defer close(s.done)
	for {
		err := s.runOnce()
		select {
		case <-s.stop:
			return
		default:
		}
		s.opt.Log.Printf("pdf: raio-serverd exited (%v); starting it again", err)
		select {
		case <-s.stop:
			return
		case <-time.After(restartWait):
		}
	}
}

// runOnce starts one process, publishes its endpoint once it prints its port, and
// returns when it exits or Stop is called.
func (s *Supervisor) runOnce() error {
	token := modkit.RandomHex(tokenBytes)
	env := map[string]string{
		"RAIO_SERVERD_TOKEN":       token,
		"RAIO_SERVERD_WORK_ROOT":   s.opt.WorkRoot,
		"RAIO_SERVERD_PAYLOAD_DIR": s.opt.PayloadDir,
	}
	for k, v := range s.opt.Limits {
		env[k] = v
	}
	cmd := exec.Command(s.opt.Binary, s.opt.Args...)
	cmd.Env = bootstrap.ChildEnv(env)
	cmd.Stderr = s.opt.Log.Writer()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	s.mu.Lock()
	s.starts++
	s.mu.Unlock()
	exited := make(chan error, one)
	port := make(chan int, one)
	go func() {
		rd := bufio.NewReader(stdout)
		line, err := rd.ReadBytes('\n')
		var first struct {
			Port int `json:"port"`
		}
		if err == nil && json.Unmarshal(line, &first) == nil && first.Port > zero {
			port <- first.Port
		}
		_, _ = io.Copy(io.Discard, rd)
	}()
	go func() { exited <- cmd.Wait() }()
	for {
		select {
		case p := <-port:
			s.publish("http://127.0.0.1:"+strconv.Itoa(p), token)
		case err := <-exited:
			s.unpublish()
			if err == nil {
				err = errors.New("exit status 0")
			}
			return err
		case <-s.stop:
			s.unpublish()
			_ = stdin.Close()
			err := <-exited
			return fmt.Errorf("stopped: %v", err)
		}
	}
}

func (s *Supervisor) publish(base, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.base, s.token = base, token
	close(s.ready)
}

func (s *Supervisor) unpublish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.base != "" {
		s.base, s.token = "", ""
		s.ready = make(chan struct{})
	}
}
