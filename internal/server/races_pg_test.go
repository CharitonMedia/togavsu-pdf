package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/CharitonMedia/togavsu-pdf/internal/serverd"
)

// testServer is a Server on a scratch schema of the test Postgres
// (TOGAVSU_TEST_DATABASE_URL, a superuser URL, as for the acceptance suite) and a
// temporary work folder, with no core and no timers. It skips when no database is
// set, as coretest does.
func testServer(t *testing.T) *Server {
	t.Helper()
	raw := os.Getenv("TOGAVSU_TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("TOGAVSU_TEST_DATABASE_URL is not set")
	}
	admin, err := sql.Open("pgx", raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "pdf_unit_" + hex.EncodeToString(b)
	if _, err := admin.Exec(`CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(`DROP SCHEMA ` + schema + ` CASCADE`) })
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ddl, err := os.ReadFile(filepath.Join("..", "..", "package", "migrations", "0001_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(ddl)); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{DB: db, WorkRoot: t.TempDir(), NoBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func writePDF(t *testing.T, s *Server, text string) string {
	t.Helper()
	p := s.tmpFile()
	if err := os.WriteFile(p, []byte(pdfMagic+" "+text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A document that is being made while the retention sweep runs keeps its working copy:
// the sweep's orphan pass waits until the document's row exists.
func TestNewDocSurvivesASweepThatRunsWhileItIsMade(t *testing.T) {
	s := testServer(t)
	ctx := t.Context()
	swept := make(chan struct{})
	var sweepErr error
	s.docPlaced = func(string) {
		go func() {
			sweepErr = s.Sweep(context.Background())
			close(swept)
		}()
		// Give the sweep the window between the folder and the row. It waits for the
		// row, so this only ends early if the sweep doesn't wait.
		select {
		case <-swept:
		case <-time.After(time.Second):
		}
	}
	d, err := s.newDoc(ctx, docRow{UserID: "user-1", Name: "sample.pdf", Origin: "upload"}, writePDF(t, s, "live"))
	if err != nil {
		t.Fatal(err)
	}
	<-swept
	if sweepErr != nil {
		t.Fatal(sweepErr)
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		t.Fatalf("the new document's working copy was swept: %v", err)
	}

	// A folder no document records is still removed.
	s.docPlaced = nil
	orphan := s.docDir("orphan-folder")
	if err := os.MkdirAll(orphan, dirMode); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an orphan folder was kept: %v", err)
	}
	if _, err := os.Stat(s.docPath(d.ID)); err != nil {
		t.Fatalf("a recorded document was swept: %v", err)
	}
}

// GET /jobs/{id} while a job finishes: the job's record is still being written (here,
// held by a row lock), but its status, result, error and finish time agree.
func TestLoadJobAnswersAFinishedJobsResultBeforeItsRecordIsWritten(t *testing.T) {
	s := testServer(t)
	ctx := t.Context()
	v := viewer{UserID: "user-1"}
	cases := []struct {
		name   string
		res    any
		err    error
		status string
	}{
		{"succeeded", map[string]any{"outputGrant": "doc-1"}, nil, jobSucceeded},
		{"failed", nil, &serverd.OpError{Code: "INVALID_INPUT", Message: "No such page."}, jobFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			j, err := s.enqueue(ctx, v, "", "op", "page_count", "", "", func(context.Context, *job) (any, error) {
				close(started)
				<-release
				return c.res, c.err
			})
			if err != nil {
				t.Fatal(err)
			}
			<-started
			tx, err := s.c.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`SELECT 1 FROM jobs WHERE id = $1 FOR UPDATE`, j.ID); err != nil {
				t.Fatal(err)
			}
			close(release)
			<-j.finished // terminal in memory; finish now waits on the row lock

			jv, err := s.loadJob(ctx, v, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if jv.Status != c.status || jv.FinishedAt == nil {
				t.Fatalf("status %q finished_at %v", jv.Status, jv.FinishedAt)
			}
			if c.err == nil {
				want, _ := json.Marshal(c.res)
				if string(jv.Result) != string(want) || jv.Error != nil {
					t.Fatalf("result %s error %s", jv.Result, jv.Error)
				}
			} else {
				var oe serverd.OpError
				if jv.Result != nil || json.Unmarshal(jv.Error, &oe) != nil || oe.Code != "INVALID_INPUT" {
					t.Fatalf("result %s error %s", jv.Result, jv.Error)
				}
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}

			// Once the record is written (finish ends the job's context last), it says
			// the same.
			<-j.ctx.Done()
			s.jobs.mu.Lock()
			delete(s.jobs.byID, j.ID)
			s.jobs.mu.Unlock()
			stored, err := s.loadJob(ctx, v, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Status != jv.Status || !sameJSON(stored.Result, jv.Result) || !sameJSON(stored.Error, jv.Error) || *stored.FinishedAt != *jv.FinishedAt {
				t.Fatalf("record %+v, memory %+v", stored, jv)
			}
		})
	}
}

// sameJSON compares two JSON values (Postgres jsonb reformats what it stores).
func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}
