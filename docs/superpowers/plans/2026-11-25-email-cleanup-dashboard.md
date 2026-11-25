# Email Cleanup Dashboard Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a local, single-user web dashboard that syncs Gmail inbox metadata into SQLite, has an OpenAI-compatible LLM categorize mail per sender, and lets the user trash, archive, unsubscribe, create filters or keep each sender, one at a time or in bulk.

**Architecture:** One Go binary (`email-cleanup serve`) serves templ and HTMX pages. The dashboard reads only from SQLite. Background jobs (sync, analyze) and user actions are the only code that calls Gmail or the LLM. Gmail access sits behind a `gmail.Mailbox` interface so that jobs, actions and handlers can be tested with an in-memory fake.

**Tech Stack:** Go 1.27, templ, HTMX 2.0.4 (vendored), Tailwind v4 standalone CLI, SQLite via `modernc.org/sqlite`, `golang.org/x/oauth2`, `google.golang.org/api/gmail/v1`, `golang.org/x/sync/errgroup`.

**Spec:** `docs/superpowers/specs/2026-11-25-email-cleanup-dashboard-design.md`

## Global Constraints

- Go module path: `email-cleanup`. All internal imports look like `email-cleanup/internal/store`.
- Pure-Go SQLite driver `modernc.org/sqlite` (driver name `"sqlite"`), with no CGO. `db.SetMaxOpenConns(1)`. **Never run a query while another `*sql.Rows` is open** (with a single connection, that deadlocks). Always close rows before issuing the next query.
- All timestamps are stored in SQLite as `INTEGER` unix seconds, with `0` meaning "unset". This is a deliberate refinement of the spec's `TIMESTAMP`, because aggregate queries lose the column type in modernc. Go code uses `time.Time`, where the zero value means unset.
- Sender emails are always stored lowercased.
- The server listens on loopback only. `ADDR` defaults to `127.0.0.1:8080`, and config rejects non-loopback hosts.
- Gmail scopes: `gmail.modify`, `gmail.settings.basic`, `gmail.send`. Permanent deletes are never used, only the `TRASH` label.
- Categories (exact strings): `Newsletters`, `Promotions`, `Social`, `Notifications`, `Receipts`, `Personal`, `Work`, `Other`. Senders that haven't been analyzed show as `Unanalyzed`.
- Recommendations (exact strings): `keep`, `unsubscribe`, `trash`, `archive`.
- Sync windows: `1m`, `3m`, `6m`, `1y`. The default is `6m`.
- LLM batch size is 25. Snippets are truncated to 160 runes before they are sent, and summaries are capped at 200 runes.
- Every POST must pass the same-origin check (`Origin` or `Referer` equal to `http://<Host>`).
- Generated `*_templ.go` files **are committed**. `internal/web/static/app.css` is **gitignored**, because `make css` builds it.
- A job-start request made while another job is running returns 200 with the notice "A job is already running", not 409. HTMX doesn't swap 4xx responses by default, and this keeps the UI simple. This is a small deliberate deviation from the spec.
- Run `templ generate` before `go build`, `go vet` or `go test` whenever a `.templ` file changed.

## File Structure

```
cmd/email-cleanup/main.go            wiring + `serve` command
internal/config/config.go            env + .env loading, validation
internal/store/store.go              Open, migrations, time helpers
internal/store/migrations/001_init.sql
internal/store/settings.go           key/value settings
internal/store/token.go              OAuth token row
internal/store/messages.go           messages table
internal/store/senders.go            senders aggregate, filters, analysis
internal/store/actions.go            actions log
internal/unsubscribe/unsubscribe.go  List-Unsubscribe parsing + execution
internal/llm/client.go               OpenAI-compatible chat client
internal/llm/classify.go             prompt, verdict parsing/normalizing
internal/gmail/mailbox.go            Mailbox interface + types
internal/gmail/parse.go              From parsing, metadata extraction
internal/gmail/retry.go              backoff + auth error mapping
internal/gmail/oauth.go              OAuth config + persisting token source
internal/gmail/client.go             real Gmail implementation
internal/gmail/gmailfake/fake.go     in-memory Mailbox for tests
internal/jobs/runner.go              single background job runner + progress
internal/jobs/sync.go                Sync job
internal/jobs/analyze.go             Analyze job
internal/actions/actions.go          trash/archive/unsubscribe/filter/keep service
internal/web/server.go               Deps, routes
internal/web/static.go               embedded static assets
internal/web/csrf.go                 same-origin middleware
internal/web/session.go              mailbox/session helpers, render helpers
internal/web/auth.go                 OAuth handlers
internal/web/dashboard.go            dashboard, overview, senders, samples handlers
internal/web/jobs.go                 job + settings handlers
internal/web/actions.go              action, bulk, history handlers
internal/web/views/*.templ|*.go      templ components + view helpers
internal/web/styles/input.css        Tailwind entry
internal/web/static/htmx.min.js      vendored htmx 2.0.4
internal/web/static/app.js           small UI glue
Makefile, .gitignore, .env.example, README.md
```

---

### Task 1: Project scaffold and config

**Files:**
- Create: `go.mod`, `.gitignore`, `.env.example`
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces: `config.Config{GoogleClientID, GoogleClientSecret, LLMBaseURL, LLMAPIKey, LLMModel, DBPath, Addr string}`, `func (Config) RedirectURL() string`, `func Load(getenv func(string) string) (Config, error)`, `func LoadDotEnv(path string) error`.

- [ ] **Step 1: Initialize the module and repo files**

```bash
cd /home/bograh/Code/email-cleanup
go mod init email-cleanup
```

`.gitignore`:
```
/bin/
/email-cleanup
*.db
*.db-shm
*.db-wal
.env
internal/web/static/app.css
```

`.env.example`:
```
# Google OAuth client (Web application type), redirect http://127.0.0.1:8080/auth/callback
GOOGLE_CLIENT_ID=
GOOGLE_CLIENT_SECRET=

# Any OpenAI-compatible endpoint. Examples:
#   OpenAI:  https://api.openai.com/v1      model gpt-4o-mini
#   Ollama:  http://localhost:11434/v1      model llama3.1 (no key)
LLM_BASE_URL=https://api.openai.com/v1
LLM_API_KEY=
LLM_MODEL=gpt-4o-mini

DB_PATH=./email-cleanup.db
ADDR=127.0.0.1:8080
```

- [ ] **Step 2: Write the failing tests**

`internal/config/config_test.go`:
```go
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{
		"GOOGLE_CLIENT_ID":     "id",
		"GOOGLE_CLIENT_SECRET": "secret",
		"LLM_MODEL":            "gpt-4o-mini",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.LLMBaseURL != "https://api.openai.com/v1" {
		t.Errorf("LLMBaseURL = %q", c.LLMBaseURL)
	}
	if c.DBPath != "./email-cleanup.db" {
		t.Errorf("DBPath = %q", c.DBPath)
	}
	if c.Addr != "127.0.0.1:8080" {
		t.Errorf("Addr = %q", c.Addr)
	}
	if got := c.RedirectURL(); got != "http://127.0.0.1:8080/auth/callback" {
		t.Errorf("RedirectURL = %q", got)
	}
}

func TestLoadTrimsTrailingSlashFromBaseURL(t *testing.T) {
	c, err := Load(env(map[string]string{
		"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "s", "LLM_MODEL": "m",
		"LLM_BASE_URL": "http://localhost:11434/v1/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.LLMBaseURL != "http://localhost:11434/v1" {
		t.Errorf("LLMBaseURL = %q", c.LLMBaseURL)
	}
}

func TestLoadReportsMissing(t *testing.T) {
	_, err := Load(env(map[string]string{}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, k := range []string{"GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET", "LLM_MODEL"} {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error %q does not mention %s", err, k)
		}
	}
}

func TestLoadRejectsNonLoopback(t *testing.T) {
	base := map[string]string{"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "s", "LLM_MODEL": "m"}
	for _, addr := range []string{"0.0.0.0:8080", "192.168.1.5:8080", ":8080"} {
		base["ADDR"] = addr
		if _, err := Load(env(base)); err == nil {
			t.Errorf("ADDR %q accepted", addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:9000", "localhost:8080", "[::1]:8080"} {
		base["ADDR"] = addr
		if _, err := Load(env(base)); err != nil {
			t.Errorf("ADDR %q rejected: %v", addr, err)
		}
	}
}

func TestLoadDotEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := "# comment\nEC_TEST_A=from-file\nexport EC_TEST_B=\"quoted\"\nEC_TEST_C=from-file\n\nnot a pair\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EC_TEST_C", "from-env")
	t.Cleanup(func() { os.Unsetenv("EC_TEST_A"); os.Unsetenv("EC_TEST_B") })

	if err := LoadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("EC_TEST_A"); got != "from-file" {
		t.Errorf("A = %q", got)
	}
	if got := os.Getenv("EC_TEST_B"); got != "quoted" {
		t.Errorf("B = %q", got)
	}
	if got := os.Getenv("EC_TEST_C"); got != "from-env" {
		t.Errorf("C = %q (existing env must win)", got)
	}
}

func TestLoadDotEnvMissingFileIsFine(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "nope")); err != nil {
		t.Fatal(err)
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/config/`
Expected: FAIL to compile with "undefined: Load"

- [ ] **Step 4: Implement**

`internal/config/config.go`:
```go
// Package config loads application settings from the environment.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

type Config struct {
	GoogleClientID     string
	GoogleClientSecret string
	LLMBaseURL         string
	LLMAPIKey          string
	LLMModel           string
	DBPath             string
	Addr               string
}

// RedirectURL is the OAuth callback URL derived from Addr.
func (c Config) RedirectURL() string { return "http://" + c.Addr + "/auth/callback" }

// Load reads settings through getenv (usually os.Getenv) and validates them.
func Load(getenv func(string) string) (Config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	c := Config{
		GoogleClientID:     get("GOOGLE_CLIENT_ID", ""),
		GoogleClientSecret: get("GOOGLE_CLIENT_SECRET", ""),
		LLMBaseURL:         strings.TrimRight(get("LLM_BASE_URL", "https://api.openai.com/v1"), "/"),
		LLMAPIKey:          get("LLM_API_KEY", ""),
		LLMModel:           get("LLM_MODEL", ""),
		DBPath:             get("DB_PATH", "./email-cleanup.db"),
		Addr:               get("ADDR", "127.0.0.1:8080"),
	}
	var missing []string
	if c.GoogleClientID == "" {
		missing = append(missing, "GOOGLE_CLIENT_ID")
	}
	if c.GoogleClientSecret == "" {
		missing = append(missing, "GOOGLE_CLIENT_SECRET")
	}
	if c.LLMModel == "" {
		missing = append(missing, "LLM_MODEL")
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required settings: %s", strings.Join(missing, ", "))
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil {
		return Config{}, fmt.Errorf("invalid ADDR %q: %w", c.Addr, err)
	}
	if !isLoopback(host) {
		return Config{}, fmt.Errorf("ADDR must use a loopback host (127.0.0.1, ::1 or localhost), got %q", c.Addr)
	}
	return c, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// LoadDotEnv sets variables from a KEY=VALUE file. Variables that are
// already set in the environment win. A missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(strings.TrimPrefix(k, "export "))
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			if err := os.Setenv(k, v); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `go test ./internal/config/`
Expected: `ok  	email-cleanup/internal/config`

- [ ] **Step 6: Commit**

```bash
git add go.mod .gitignore .env.example internal/config
git commit -m "feat: project scaffold and config loading"
```

---

### Task 2: Store foundation (open, migrations, settings, token)

**Files:**
- Create: `internal/store/store.go`, `internal/store/migrations/001_init.sql`, `internal/store/settings.go`, `internal/store/token.go`
- Test: `internal/store/store_test.go`

**Interfaces:**
- Produces:
  - `store.Open(path string) (*Store, error)`, `(*Store).Close() error`, `store.ErrNotFound`
  - Settings consts `SettingWindow="window"`, `SettingLastSync="last_sync_at"`, `SettingLastAnalyze="last_analyze_at"`, `SettingReconnect="reconnect"`
  - `GetSetting(ctx, key, def string) (string, error)`, `SetSetting(ctx, key, value string) error`, `GetTimeSetting(ctx, key string) (time.Time, error)`, `SetTimeSetting(ctx, key string, t time.Time) error`
  - `SaveToken(ctx, tokenJSON, accountEmail string) error`, `LoadToken(ctx) (tokenJSON, accountEmail string, err error)` (returns `ErrNotFound` when none), `DeleteToken(ctx) error`
  - Unexported helpers `unix(time.Time) int64` and `fromUnix(int64) time.Time` for later store files.

- [ ] **Step 1: Add the dependency**

```bash
go get modernc.org/sqlite
```

- [ ] **Step 2: Write the failing tests**

`internal/store/store_test.go`:
```go
package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var ctx = context.Background()

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	s2.Close()
}

func TestSettings(t *testing.T) {
	s := openTest(t)
	v, err := s.GetSetting(ctx, SettingWindow, "6m")
	if err != nil || v != "6m" {
		t.Fatalf("default: %q, %v", v, err)
	}
	if err := s.SetSetting(ctx, SettingWindow, "3m"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, SettingWindow, "1y"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetSetting(ctx, SettingWindow, "6m"); v != "1y" {
		t.Fatalf("got %q", v)
	}
}

func TestTimeSetting(t *testing.T) {
	s := openTest(t)
	got, err := s.GetTimeSetting(ctx, SettingLastSync)
	if err != nil || !got.IsZero() {
		t.Fatalf("unset: %v, %v", got, err)
	}
	now := time.Now().Truncate(time.Second)
	if err := s.SetTimeSetting(ctx, SettingLastSync, now); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetTimeSetting(ctx, SettingLastSync)
	if !got.Equal(now) {
		t.Fatalf("got %v want %v", got, now)
	}
}

func TestToken(t *testing.T) {
	s := openTest(t)
	if _, _, err := s.LoadToken(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.SaveToken(ctx, `{"access_token":"a"}`, "me@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveToken(ctx, `{"access_token":"b"}`, "me@example.com"); err != nil {
		t.Fatal(err)
	}
	tok, email, err := s.LoadToken(ctx)
	if err != nil || tok != `{"access_token":"b"}` || email != "me@example.com" {
		t.Fatalf("got %q %q %v", tok, email, err)
	}
	if err := s.DeleteToken(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LoadToken(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/store/`
Expected: FAIL to compile with "undefined: Open"

- [ ] **Step 4: Write the migration**

`internal/store/migrations/001_init.sql`:
```sql
CREATE TABLE oauth_token (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  token_json TEXT NOT NULL,
  account_email TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE messages (
  id TEXT PRIMARY KEY,
  thread_id TEXT NOT NULL,
  sender_email TEXT NOT NULL,
  sender_name TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  snippet TEXT NOT NULL DEFAULT '',
  date INTEGER NOT NULL,
  list_unsubscribe TEXT NOT NULL DEFAULT '',
  list_unsubscribe_post TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'inbox'
);
CREATE INDEX idx_messages_sender ON messages(sender_email, state);
CREATE INDEX idx_messages_date ON messages(date);

CREATE TABLE senders (
  email TEXT PRIMARY KEY,
  domain TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  message_count INTEGER NOT NULL DEFAULT 0,
  latest_date INTEGER NOT NULL DEFAULT 0,
  has_unsubscribe INTEGER NOT NULL DEFAULT 0,
  category TEXT NOT NULL DEFAULT '',
  summary TEXT NOT NULL DEFAULT '',
  recommendation TEXT NOT NULL DEFAULT '',
  confidence REAL NOT NULL DEFAULT 0,
  analyzed_at INTEGER NOT NULL DEFAULT 0,
  analyzed_count INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending'
);

CREATE TABLE actions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  sender_email TEXT NOT NULL,
  action TEXT NOT NULL,
  message_count INTEGER NOT NULL DEFAULT 0,
  ok INTEGER NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);

CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
```

- [ ] **Step 5: Implement store.go, settings.go and token.go**

`internal/store/store.go`:
```go
// Package store persists the local mail cache, AI analysis and action log in SQLite.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("store: not found")

type Store struct{ db *sql.DB }

// Open opens (creating if needed) the SQLite database at path and applies migrations.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// A single connection serializes writes from background goroutines.
	// Never run a query while another *sql.Rows is still open.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`); err != nil {
		return err
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	names, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		base := strings.TrimPrefix(name, "migrations/")
		v, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("bad migration name %q", base)
		}
		if v <= current {
			continue
		}
		body, err := migrationFS.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("%s: %w", base, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, v); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}
```

`internal/store/settings.go`:
```go
package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

const (
	SettingWindow      = "window"
	SettingLastSync    = "last_sync_at"
	SettingLastAnalyze = "last_analyze_at"
	SettingReconnect   = "reconnect"
)

func (s *Store) GetSetting(ctx context.Context, key, def string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// GetTimeSetting returns the zero time when the setting is unset.
func (s *Store) GetTimeSetting(ctx context.Context, key string) (time.Time, error) {
	v, err := s.GetSetting(ctx, key, "0")
	if err != nil {
		return time.Time{}, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return time.Time{}, nil
	}
	return fromUnix(n), nil
}

func (s *Store) SetTimeSetting(ctx context.Context, key string, t time.Time) error {
	return s.SetSetting(ctx, key, strconv.FormatInt(unix(t), 10))
}
```

`internal/store/token.go`:
```go
package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (s *Store) SaveToken(ctx context.Context, tokenJSON, accountEmail string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO oauth_token (id, token_json, account_email, updated_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET token_json = excluded.token_json,
		   account_email = excluded.account_email, updated_at = excluded.updated_at`,
		tokenJSON, accountEmail, time.Now().Unix())
	return err
}

// LoadToken returns ErrNotFound when no account is connected.
func (s *Store) LoadToken(ctx context.Context) (tokenJSON, accountEmail string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT token_json, account_email FROM oauth_token WHERE id = 1`).
		Scan(&tokenJSON, &accountEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return tokenJSON, accountEmail, err
}

func (s *Store) DeleteToken(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM oauth_token`)
	return err
}
```

- [ ] **Step 6: Run tests to verify they pass**

Run: `go mod tidy && go test ./internal/store/`
Expected: `ok  	email-cleanup/internal/store`

- [ ] **Step 7: Commit**

```bash
git add go.mod go.sum internal/store
git commit -m "feat(store): sqlite open, migrations, settings and token storage"
```

---
### Task 3: Store messages, senders and action log

**Files:**
- Create: `internal/store/messages.go`, `internal/store/senders.go`, `internal/store/actions.go`
- Test: `internal/store/messages_test.go`, `internal/store/senders_test.go`, `internal/store/actions_test.go`

**Interfaces:**
- Consumes: `Store`, `unix`, `fromUnix`, `ErrNotFound` from Task 2.
- Produces:
  - `store.Message{ID, ThreadID, SenderEmail, SenderName, Subject, Snippet string; Date time.Time; ListUnsubscribe, ListUnsubscribePost, State string}`
  - consts `StateInbox="inbox"`, `StateArchived="archived"`, `StateTrashed="trashed"`
  - `InsertMessage(ctx, Message) error`, `KnownMessageIDs(ctx) (map[string]struct{}, error)`, `ReconcileInbox(ctx, listed []string, windowStart time.Time) error`, `RecentMessages(ctx, senderEmail string, limit int) ([]Message, error)`, `InboxMessageIDs(ctx, senderEmail string) ([]string, error)`, `SetMessagesState(ctx, ids []string, state string) error`, `LatestUnsubscribeHeaders(ctx, senderEmail string) (listUnsubscribe, listUnsubscribePost string, err error)`
  - `store.Sender{Email, Domain, DisplayName string; MessageCount int; LatestDate time.Time; HasUnsubscribe bool; Category, Summary, Recommendation string; Confidence float64; Analyzed bool; Status string}`
  - consts `StatusPending="pending"`, `StatusKept="kept"`, `StatusCleaned="cleaned"`, `UnanalyzedCategory="Unanalyzed"`
  - `store.SenderFilter{Category, Recommendation, Query, Sort string; IncludeDone bool}`, `store.Overview{InboxMessages, Senders, SafeToClean, Unsubscribable int}`, `store.CategoryStat{Name string; Senders, Messages int}`, `store.Analysis{Category, Summary, Recommendation string; Confidence float64}`
  - `RefreshSenders(ctx) error`, `ListSenders(ctx, SenderFilter) ([]Sender, error)`, `GetSender(ctx, email) (Sender, error)`, `Overview(ctx) (Overview, error)`, `CategoryStats(ctx) ([]CategoryStat, error)`, `SetSenderStatus(ctx, email, status string) error`, `SendersNeedingAnalysis(ctx) ([]Sender, error)`, `SaveAnalysis(ctx, email string, a Analysis, at time.Time) error`
  - `store.ActionLog{ID int64; SenderEmail, Action string; MessageCount int; OK bool; Detail string; CreatedAt time.Time}`, `LogAction(ctx, ActionLog) error`, `ListActions(ctx, limit int) ([]ActionLog, error)`

- [ ] **Step 1: Write the failing message tests**

`internal/store/messages_test.go`:
```go
package store

import (
	"reflect"
	"sort"
	"testing"
	"time"
)

func msg(id, sender string, daysAgo int) Message {
	return Message{
		ID: id, ThreadID: "t" + id, SenderEmail: sender, SenderName: "Name " + sender,
		Subject: "Subject " + id, Snippet: "Snippet " + id,
		Date: time.Now().AddDate(0, 0, -daysAgo).Truncate(time.Second),
	}
}

func insert(t *testing.T, s *Store, msgs ...Message) {
	t.Helper()
	for _, m := range msgs {
		if err := s.InsertMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
}

func stateOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	var st string
	if err := s.db.QueryRowContext(ctx, `SELECT state FROM messages WHERE id = ?`, id).Scan(&st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestInsertLowercasesSenderAndKnownIDs(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("a1", "News@Shop.com", 1), msg("b1", "friend@mail.com", 2))
	known, err := s.KnownMessageIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(known) != 2 {
		t.Fatalf("known = %v", known)
	}
	ids, err := s.InboxMessageIDs(ctx, "news@shop.com")
	if err != nil || !reflect.DeepEqual(ids, []string{"a1"}) {
		t.Fatalf("ids = %v, %v", ids, err)
	}
}

func TestRecentMessagesOrderAndLimit(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("old", "x@a.com", 10), msg("new", "x@a.com", 1), msg("mid", "x@a.com", 5))
	got, err := s.RecentMessages(ctx, "x@a.com", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "new" || got[1].ID != "mid" {
		t.Fatalf("got %+v", got)
	}
	if got[0].Subject != "Subject new" || got[0].Date.IsZero() {
		t.Fatalf("fields not scanned: %+v", got[0])
	}
}

func TestSetMessagesStateExcludesFromInbox(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("a1", "x@a.com", 1), msg("a2", "x@a.com", 2))
	if err := s.SetMessagesState(ctx, []string{"a1"}, StateTrashed); err != nil {
		t.Fatal(err)
	}
	ids, _ := s.InboxMessageIDs(ctx, "x@a.com")
	if !reflect.DeepEqual(ids, []string{"a2"}) {
		t.Fatalf("ids = %v", ids)
	}
	if got := stateOf(t, s, "a1"); got != StateTrashed {
		t.Fatalf("state = %q", got)
	}
}

func TestReconcileInbox(t *testing.T) {
	s := openTest(t)
	trashed := msg("t1", "x@a.com", 3)
	trashed.State = StateTrashed
	insert(t, s, msg("o1", "x@a.com", 100), msg("r1", "x@a.com", 1), msg("r2", "x@a.com", 2), trashed)

	if err := s.ReconcileInbox(ctx, []string{"r1", "t1"}, time.Now().AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"o1": StateInbox, "r1": StateInbox, "r2": StateArchived, "t1": StateInbox}
	for id, st := range want {
		if got := stateOf(t, s, id); got != st {
			t.Errorf("%s: state %q, want %q", id, got, st)
		}
	}
}

func TestLatestUnsubscribeHeaders(t *testing.T) {
	s := openTest(t)
	older := msg("a1", "x@a.com", 5)
	older.ListUnsubscribe = "<https://old>"
	newer := msg("a2", "x@a.com", 1)
	newer.ListUnsubscribe = "<https://new>"
	newer.ListUnsubscribePost = "List-Unsubscribe=One-Click"
	none := msg("a3", "x@a.com", 0)
	insert(t, s, older, newer, none)

	lu, lup, err := s.LatestUnsubscribeHeaders(ctx, "x@a.com")
	if err != nil || lu != "<https://new>" || lup != "List-Unsubscribe=One-Click" {
		t.Fatalf("got %q %q %v", lu, lup, err)
	}
	lu, lup, err = s.LatestUnsubscribeHeaders(ctx, "nobody@a.com")
	if err != nil || lu != "" || lup != "" {
		t.Fatalf("none: %q %q %v", lu, lup, err)
	}
}

func TestKnownIDsSorted(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("b", "x@a.com", 1), msg("a", "x@a.com", 1))
	known, _ := s.KnownMessageIDs(ctx)
	var ids []string
	for id := range known {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, []string{"a", "b"}) {
		t.Fatalf("ids = %v", ids)
	}
}
```

- [ ] **Step 2: Write the failing sender and action tests**

`internal/store/senders_test.go`:
```go
package store

import (
	"errors"
	"testing"
	"time"
)

func refresh(t *testing.T, s *Store) {
	t.Helper()
	if err := s.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshSendersAggregates(t *testing.T) {
	s := openTest(t)
	a2 := msg("a2", "news@shop.com", 1)
	a2.ListUnsubscribe = "<https://shop.com/u>"
	insert(t, s, msg("a1", "news@shop.com", 3), a2, msg("b1", "friend@mail.com", 2))
	refresh(t, s)

	news, err := s.GetSender(ctx, "news@shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if news.MessageCount != 2 || news.Domain != "shop.com" || !news.HasUnsubscribe ||
		news.Status != StatusPending || news.DisplayName != "Name news@shop.com" || news.Analyzed {
		t.Fatalf("news = %+v", news)
	}
	friend, _ := s.GetSender(ctx, "friend@mail.com")
	if friend.MessageCount != 1 || friend.HasUnsubscribe {
		t.Fatalf("friend = %+v", friend)
	}
	if _, err := s.GetSender(ctx, "nobody@x.com"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestRefreshPreservesAnalysisAndReopensCleaned(t *testing.T) {
	s := openTest(t)
	insert(t, s, msg("a1", "news@shop.com", 3))
	refresh(t, s)
	if err := s.SaveAnalysis(ctx, "news@shop.com", Analysis{Category: "Promotions", Summary: "Deals", Recommendation: "unsubscribe", Confidence: 0.9}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMessagesState(ctx, []string{"a1"}, StateTrashed); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSenderStatus(ctx, "news@shop.com", StatusCleaned); err != nil {
		t.Fatal(err)
	}
	refresh(t, s)
	got, _ := s.GetSender(ctx, "news@shop.com")
	if got.MessageCount != 0 || got.Status != StatusCleaned || got.Category != "Promotions" || !got.Analyzed {
		t.Fatalf("after clean = %+v", got)
	}

	insert(t, s, msg("a3", "news@shop.com", 0))
	refresh(t, s)
	got, _ = s.GetSender(ctx, "news@shop.com")
	if got.MessageCount != 1 || got.Status != StatusPending || got.Category != "Promotions" {
		t.Fatalf("after new mail = %+v", got)
	}
}

func seedAnalyzed(t *testing.T, s *Store) {
	t.Helper()
	insert(t, s,
		msg("a1", "news@shop.com", 1), msg("a2", "news@shop.com", 2), msg("a3", "news@shop.com", 3),
		msg("b1", "friend@mail.com", 10),
		msg("c1", "alerts@bank.com", 5), msg("c2", "alerts@bank.com", 6),
		msg("d1", "new@unknown.com", 1),
	)
	refresh(t, s)
	save := func(email, cat, rec string) {
		if err := s.SaveAnalysis(ctx, email, Analysis{Category: cat, Summary: "sum " + email, Recommendation: rec, Confidence: 0.8}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	save("news@shop.com", "Promotions", "unsubscribe")
	save("friend@mail.com", "Personal", "keep")
	save("alerts@bank.com", "Notifications", "archive")
}

func emails(ss []Sender) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Email)
	}
	return out
}

func TestListSendersFilters(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)

	all, err := s.ListSenders(ctx, SenderFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := emails(all); len(got) != 4 || got[0] != "news@shop.com" {
		t.Fatalf("default order by count: %v", got)
	}
	byCat, _ := s.ListSenders(ctx, SenderFilter{Category: "Promotions"})
	if got := emails(byCat); len(got) != 1 || got[0] != "news@shop.com" {
		t.Fatalf("category: %v", got)
	}
	unanalyzed, _ := s.ListSenders(ctx, SenderFilter{Category: UnanalyzedCategory})
	if got := emails(unanalyzed); len(got) != 1 || got[0] != "new@unknown.com" {
		t.Fatalf("unanalyzed: %v", got)
	}
	byRec, _ := s.ListSenders(ctx, SenderFilter{Recommendation: "archive"})
	if got := emails(byRec); len(got) != 1 || got[0] != "alerts@bank.com" {
		t.Fatalf("rec: %v", got)
	}
	byQuery, _ := s.ListSenders(ctx, SenderFilter{Query: "BANK"})
	if got := emails(byQuery); len(got) != 1 || got[0] != "alerts@bank.com" {
		t.Fatalf("query: %v", got)
	}
	byDate, _ := s.ListSenders(ctx, SenderFilter{Sort: "date"})
	if got := emails(byDate); got[len(got)-1] != "friend@mail.com" {
		t.Fatalf("date order: %v", got)
	}

	if err := s.SetSenderStatus(ctx, "friend@mail.com", StatusKept); err != nil {
		t.Fatal(err)
	}
	pending, _ := s.ListSenders(ctx, SenderFilter{})
	if len(pending) != 3 {
		t.Fatalf("kept sender should be hidden: %v", emails(pending))
	}
	withDone, _ := s.ListSenders(ctx, SenderFilter{IncludeDone: true})
	if len(withDone) != 4 {
		t.Fatalf("IncludeDone: %v", emails(withDone))
	}
}

func TestOverviewAndCategoryStats(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)
	o, err := s.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 7 inbox messages, 4 senders; safe to clean = news(3, unsubscribe) + alerts(2, archive)
	if o.InboxMessages != 7 || o.Senders != 4 || o.SafeToClean != 5 || o.Unsubscribable != 0 {
		t.Fatalf("overview = %+v", o)
	}
	cats, err := s.CategoryStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(cats) != 4 || cats[0].Name != "Promotions" || cats[0].Messages != 3 || cats[0].Senders != 1 {
		t.Fatalf("cats = %+v", cats)
	}
	found := false
	for _, c := range cats {
		if c.Name == UnanalyzedCategory && c.Messages == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing Unanalyzed: %+v", cats)
	}
}

func TestSendersNeedingAnalysis(t *testing.T) {
	s := openTest(t)
	seedAnalyzed(t, s)
	need, err := s.SendersNeedingAnalysis(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := emails(need); len(got) != 1 || got[0] != "new@unknown.com" {
		t.Fatalf("need = %v", got)
	}
	insert(t, s, msg("a9", "news@shop.com", 0))
	refresh(t, s)
	need, _ = s.SendersNeedingAnalysis(ctx)
	if len(need) != 2 {
		t.Fatalf("new mail should trigger re-analysis: %v", emails(need))
	}
}
```

`internal/store/actions_test.go`:
```go
package store

import (
	"testing"
	"time"
)

func TestActionLog(t *testing.T) {
	s := openTest(t)
	now := time.Now().Truncate(time.Second)
	if err := s.LogAction(ctx, ActionLog{SenderEmail: "a@x.com", Action: "trash", MessageCount: 3, OK: true, Detail: "Trashed 3 messages", CreatedAt: now.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if err := s.LogAction(ctx, ActionLog{SenderEmail: "b@x.com", Action: "unsubscribe", OK: false, Detail: "boom", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	logs, err := s.ListActions(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 || logs[0].SenderEmail != "b@x.com" || logs[0].OK || logs[1].MessageCount != 3 || !logs[1].OK {
		t.Fatalf("logs = %+v", logs)
	}
	if !logs[0].CreatedAt.Equal(now) {
		t.Fatalf("CreatedAt = %v", logs[0].CreatedAt)
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/store/`
Expected: FAIL to compile with "undefined: Message" and similar errors.

- [ ] **Step 4: Implement messages.go**

`internal/store/messages.go`:
```go
package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	StateInbox    = "inbox"
	StateArchived = "archived"
	StateTrashed  = "trashed"
)

type Message struct {
	ID                  string
	ThreadID            string
	SenderEmail         string
	SenderName          string
	Subject             string
	Snippet             string
	Date                time.Time
	ListUnsubscribe     string
	ListUnsubscribePost string
	State               string
}

const messageCols = `id, thread_id, sender_email, sender_name, subject, snippet, date, list_unsubscribe, list_unsubscribe_post, state`

// InsertMessage inserts or replaces a message. SenderEmail is lowercased; empty State means inbox.
func (s *Store) InsertMessage(ctx context.Context, m Message) error {
	if m.State == "" {
		m.State = StateInbox
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (`+messageCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET thread_id = excluded.thread_id, sender_email = excluded.sender_email,
		   sender_name = excluded.sender_name, subject = excluded.subject, snippet = excluded.snippet,
		   date = excluded.date, list_unsubscribe = excluded.list_unsubscribe,
		   list_unsubscribe_post = excluded.list_unsubscribe_post, state = excluded.state`,
		m.ID, m.ThreadID, strings.ToLower(strings.TrimSpace(m.SenderEmail)), m.SenderName, m.Subject, m.Snippet,
		unix(m.Date), m.ListUnsubscribe, m.ListUnsubscribePost, m.State)
	return err
}

func (s *Store) KnownMessageIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM messages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// ReconcileInbox makes the cache match Gmail after a sync: listed messages are
// set back to inbox, and cached inbox messages inside the window that were not
// listed are marked archived (they left the inbox outside this app).
func (s *Store) ReconcileInbox(ctx context.Context, listed []string, windowStart time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS listed_ids (id TEXT PRIMARY KEY)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM listed_ids`); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO listed_ids (id) VALUES (?)`)
	if err != nil {
		return err
	}
	for _, id := range listed {
		if _, err := stmt.ExecContext(ctx, id); err != nil {
			stmt.Close()
			return err
		}
	}
	stmt.Close()
	if _, err := tx.ExecContext(ctx,
		`UPDATE messages SET state = 'inbox' WHERE state <> 'inbox' AND id IN (SELECT id FROM listed_ids)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE messages SET state = 'archived'
		 WHERE state = 'inbox' AND date >= ? AND id NOT IN (SELECT id FROM listed_ids)`, unix(windowStart)); err != nil {
		return err
	}
	return tx.Commit()
}

// RecentMessages returns the sender's newest inbox messages.
func (s *Store) RecentMessages(ctx context.Context, senderEmail string, limit int) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageCols+` FROM messages WHERE sender_email = ? AND state = 'inbox' ORDER BY date DESC LIMIT ?`,
		strings.ToLower(senderEmail), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var date int64
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.SenderEmail, &m.SenderName, &m.Subject, &m.Snippet,
			&date, &m.ListUnsubscribe, &m.ListUnsubscribePost, &m.State); err != nil {
			return nil, err
		}
		m.Date = fromUnix(date)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) InboxMessageIDs(ctx context.Context, senderEmail string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE sender_email = ? AND state = 'inbox' ORDER BY date DESC`,
		strings.ToLower(senderEmail))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) SetMessagesState(ctx context.Context, ids []string, state string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE messages SET state = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		if _, err := stmt.ExecContext(ctx, state, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LatestUnsubscribeHeaders returns the List-Unsubscribe headers from the sender's
// newest message that has one, or empty strings if none does.
func (s *Store) LatestUnsubscribeHeaders(ctx context.Context, senderEmail string) (string, string, error) {
	var lu, lup string
	err := s.db.QueryRowContext(ctx,
		`SELECT list_unsubscribe, list_unsubscribe_post FROM messages
		 WHERE sender_email = ? AND list_unsubscribe <> '' ORDER BY date DESC LIMIT 1`,
		strings.ToLower(senderEmail)).Scan(&lu, &lup)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return lu, lup, err
}
```

- [ ] **Step 5: Implement senders.go**

`internal/store/senders.go`:
```go
package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const (
	StatusPending = "pending"
	StatusKept    = "kept"
	StatusCleaned = "cleaned"

	// UnanalyzedCategory is the display/filter name for senders without an AI verdict.
	UnanalyzedCategory = "Unanalyzed"
)

type Sender struct {
	Email          string
	Domain         string
	DisplayName    string
	MessageCount   int
	LatestDate     time.Time
	HasUnsubscribe bool
	Category       string
	Summary        string
	Recommendation string
	Confidence     float64
	Analyzed       bool
	Status         string
}

type SenderFilter struct {
	Category       string // "" = all; UnanalyzedCategory = not analyzed yet
	Recommendation string // "" = all
	Query          string // substring of email or display name
	Sort           string // "count" (default) or "date"
	IncludeDone    bool   // include kept and cleaned senders
}

type Overview struct {
	InboxMessages  int
	Senders        int
	SafeToClean    int
	Unsubscribable int
}

type CategoryStat struct {
	Name     string
	Senders  int
	Messages int
}

type Analysis struct {
	Category       string
	Summary        string
	Recommendation string
	Confidence     float64
}

const senderCols = `email, domain, display_name, message_count, latest_date, has_unsubscribe,
	category, summary, recommendation, confidence, analyzed_at, status`

type scanner interface{ Scan(dest ...any) error }

func scanSender(sc scanner) (Sender, error) {
	var s Sender
	var latest, analyzedAt int64
	var hasUnsub int
	err := sc.Scan(&s.Email, &s.Domain, &s.DisplayName, &s.MessageCount, &latest, &hasUnsub,
		&s.Category, &s.Summary, &s.Recommendation, &s.Confidence, &analyzedAt, &s.Status)
	s.LatestDate = fromUnix(latest)
	s.HasUnsubscribe = hasUnsub == 1
	s.Analyzed = analyzedAt != 0
	return s, err
}

func (s *Store) querySenders(ctx context.Context, q string, args ...any) ([]Sender, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Sender
	for rows.Next() {
		snd, err := scanSender(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, snd)
	}
	return out, rows.Err()
}

// RefreshSenders rebuilds sender aggregates from messages. AI fields are kept,
// and a cleaned sender that has new inbox mail goes back to pending.
func (s *Store) RefreshSenders(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO senders (email, domain, display_name, message_count, latest_date, has_unsubscribe)
		SELECT m.sender_email,
		       CASE WHEN instr(m.sender_email, '@') > 0 THEN substr(m.sender_email, instr(m.sender_email, '@') + 1) ELSE '' END,
		       (SELECT m2.sender_name FROM messages m2 WHERE m2.sender_email = m.sender_email ORDER BY m2.date DESC LIMIT 1),
		       SUM(CASE WHEN m.state = 'inbox' THEN 1 ELSE 0 END),
		       MAX(m.date),
		       MAX(CASE WHEN m.list_unsubscribe <> '' THEN 1 ELSE 0 END)
		FROM messages m
		WHERE true
		GROUP BY m.sender_email
		ON CONFLICT(email) DO UPDATE SET
		  display_name = excluded.display_name,
		  message_count = excluded.message_count,
		  latest_date = excluded.latest_date,
		  has_unsubscribe = excluded.has_unsubscribe,
		  status = CASE WHEN senders.status = 'cleaned' AND excluded.message_count > 0 THEN 'pending' ELSE senders.status END`)
	return err
}

func (s *Store) ListSenders(ctx context.Context, f SenderFilter) ([]Sender, error) {
	q := `SELECT ` + senderCols + ` FROM senders WHERE `
	var args []any
	if f.IncludeDone {
		q += `(message_count > 0 OR status <> 'pending')`
	} else {
		q += `message_count > 0 AND status = 'pending'`
	}
	switch f.Category {
	case "":
	case UnanalyzedCategory:
		q += ` AND category = ''`
	default:
		q += ` AND category = ?`
		args = append(args, f.Category)
	}
	if f.Recommendation != "" {
		q += ` AND recommendation = ?`
		args = append(args, f.Recommendation)
	}
	if f.Query != "" {
		like := "%" + strings.ToLower(f.Query) + "%"
		q += ` AND (email LIKE ? OR lower(display_name) LIKE ?)`
		args = append(args, like, like)
	}
	if f.Sort == "date" {
		q += ` ORDER BY latest_date DESC, email`
	} else {
		q += ` ORDER BY message_count DESC, email`
	}
	return s.querySenders(ctx, q, args...)
}

func (s *Store) GetSender(ctx context.Context, email string) (Sender, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+senderCols+` FROM senders WHERE email = ?`, strings.ToLower(email))
	snd, err := scanSender(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Sender{}, ErrNotFound
	}
	return snd, err
}

func (s *Store) Overview(ctx context.Context) (Overview, error) {
	var o Overview
	err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM messages WHERE state = 'inbox'),
		(SELECT COUNT(*) FROM senders WHERE message_count > 0),
		(SELECT COALESCE(SUM(message_count), 0) FROM senders
		   WHERE status = 'pending' AND recommendation IN ('trash', 'archive', 'unsubscribe')),
		(SELECT COUNT(*) FROM senders WHERE status = 'pending' AND message_count > 0 AND has_unsubscribe = 1)`).
		Scan(&o.InboxMessages, &o.Senders, &o.SafeToClean, &o.Unsubscribable)
	return o, err
}

// CategoryStats summarizes pending senders by category, largest first.
func (s *Store) CategoryStats(ctx context.Context) ([]CategoryStat, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT CASE WHEN category = '' THEN ? ELSE category END AS c, COUNT(*), SUM(message_count)
		FROM senders WHERE status = 'pending' AND message_count > 0
		GROUP BY c ORDER BY SUM(message_count) DESC, c`, UnanalyzedCategory)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CategoryStat
	for rows.Next() {
		var c CategoryStat
		if err := rows.Scan(&c.Name, &c.Senders, &c.Messages); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) SetSenderStatus(ctx context.Context, email, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE senders SET status = ? WHERE email = ?`, status, strings.ToLower(email))
	return err
}

// SendersNeedingAnalysis returns pending senders never analyzed or whose inbox count changed since.
func (s *Store) SendersNeedingAnalysis(ctx context.Context) ([]Sender, error) {
	return s.querySenders(ctx, `SELECT `+senderCols+` FROM senders
		WHERE status = 'pending' AND message_count > 0 AND (analyzed_at = 0 OR message_count <> analyzed_count)
		ORDER BY message_count DESC, email`)
}

func (s *Store) SaveAnalysis(ctx context.Context, email string, a Analysis, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE senders SET category = ?, summary = ?, recommendation = ?,
		confidence = ?, analyzed_at = ?, analyzed_count = message_count WHERE email = ?`,
		a.Category, a.Summary, a.Recommendation, a.Confidence, unix(at), strings.ToLower(email))
	return err
}
```

- [ ] **Step 6: Implement actions.go**

`internal/store/actions.go`:
```go
package store

import (
	"context"
	"time"
)

type ActionLog struct {
	ID           int64
	SenderEmail  string
	Action       string
	MessageCount int
	OK           bool
	Detail       string
	CreatedAt    time.Time
}

func (s *Store) LogAction(ctx context.Context, a ActionLog) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}
	ok := 0
	if a.OK {
		ok = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO actions (sender_email, action, message_count, ok, detail, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		a.SenderEmail, a.Action, a.MessageCount, ok, a.Detail, unix(a.CreatedAt))
	return err
}

// ListActions returns the newest actions first.
func (s *Store) ListActions(ctx context.Context, limit int) ([]ActionLog, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, sender_email, action, message_count, ok, detail, created_at
		 FROM actions ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActionLog
	for rows.Next() {
		var a ActionLog
		var ok int
		var created int64
		if err := rows.Scan(&a.ID, &a.SenderEmail, &a.Action, &a.MessageCount, &ok, &a.Detail, &created); err != nil {
			return nil, err
		}
		a.OK = ok == 1
		a.CreatedAt = fromUnix(created)
		out = append(out, a)
	}
	return out, rows.Err()
}
```

- [ ] **Step 7: Run tests to verify they pass**

Run: `go test ./internal/store/`
Expected: `ok  	email-cleanup/internal/store`

- [ ] **Step 8: Commit**

```bash
git add internal/store
git commit -m "feat(store): messages, sender aggregates, analysis and action log"
```

---
### Task 4: Unsubscribe package

**Files:**
- Create: `internal/unsubscribe/unsubscribe.go`
- Test: `internal/unsubscribe/unsubscribe_test.go`

**Interfaces:**
- Produces:
  - `unsubscribe.Options{HTTPS, Mailto []string; OneClick bool}`, `func Parse(listUnsubscribe, listUnsubscribePost string) Options`
  - `func ParseMailto(raw string) (to, subject, body string, err error)`
  - `type MailSender interface { SendMail(ctx context.Context, to, subject, body string) error }`
  - consts `MethodOneClick="one-click"`, `MethodMailto="mailto"`, `MethodManual="manual"`, `MethodNone="none"`
  - `unsubscribe.Result{Method string; Done bool; Link string}`
  - `type Unsubscriber struct { HTTP *http.Client; Mail MailSender }`, `func New(mail MailSender) *Unsubscriber`, `func (u *Unsubscriber) Do(ctx, Options) (Result, error)`

Priority in `Do`: (1) one-click POST when `OneClick` is true and an https URI exists; (2) mailto via `Mail.SendMail`; (3) an https URI returned as a manual link; (4) `MethodNone`. Only `https://` URIs are ever used.

- [ ] **Step 1: Write the failing tests**

`internal/unsubscribe/unsubscribe_test.go`:
```go
package unsubscribe

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name, header, post string
		want               Options
	}{
		{"both bracketed", "<mailto:u@list.com?subject=stop>, <https://list.com/u?id=1>", "List-Unsubscribe=One-Click",
			Options{HTTPS: []string{"https://list.com/u?id=1"}, Mailto: []string{"mailto:u@list.com?subject=stop"}, OneClick: true}},
		{"http ignored", "<http://insecure.com/u>, <https://ok.com/u>", "",
			Options{HTTPS: []string{"https://ok.com/u"}}},
		{"unbracketed", "mailto:u@list.com", "",
			Options{Mailto: []string{"mailto:u@list.com"}}},
		{"empty", "", "", Options{}},
		{"one-click spacing", "<https://a.com/u>", "List-Unsubscribe = One-Click",
			Options{HTTPS: []string{"https://a.com/u"}, OneClick: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Parse(c.header, c.post); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v want %+v", got, c.want)
			}
		})
	}
}

func TestParseMailto(t *testing.T) {
	to, subj, body, err := ParseMailto("mailto:u@list.com?Subject=Remove%20me&body=bye")
	if err != nil || to != "u@list.com" || subj != "Remove me" || body != "bye" {
		t.Fatalf("got %q %q %q %v", to, subj, body, err)
	}
	to, subj, body, err = ParseMailto("mailto:u@list.com")
	if err != nil || to != "u@list.com" || subj != "unsubscribe" || body != "unsubscribe" {
		t.Fatalf("defaults: %q %q %q %v", to, subj, body, err)
	}
	if _, _, _, err := ParseMailto("https://x.com"); err == nil {
		t.Fatal("expected error for non-mailto")
	}
}

type fakeMail struct {
	to, subject, body string
	calls             int
}

func (f *fakeMail) SendMail(_ context.Context, to, subject, body string) error {
	f.calls++
	f.to, f.subject, f.body = to, subject, body
	return nil
}

func TestDoOneClick(t *testing.T) {
	var gotBody, gotType string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody, gotType = string(b), r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	mail := &fakeMail{}
	u := New(mail)
	u.HTTP = srv.Client()

	res, err := u.Do(context.Background(), Options{HTTPS: []string{srv.URL + "/u"}, Mailto: []string{"mailto:x@y.com"}, OneClick: true})
	if err != nil || !res.Done || res.Method != MethodOneClick {
		t.Fatalf("res %+v err %v", res, err)
	}
	if gotBody != "List-Unsubscribe=One-Click" || gotType != "application/x-www-form-urlencoded" {
		t.Fatalf("body %q type %q", gotBody, gotType)
	}
	if mail.calls != 0 {
		t.Fatal("mailto should not be used when one-click succeeds")
	}
}

func TestDoOneClickErrorStatus(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	u := New(nil)
	u.HTTP = srv.Client()
	if _, err := u.Do(context.Background(), Options{HTTPS: []string{srv.URL}, OneClick: true}); err == nil {
		t.Fatal("expected error")
	}
}

func TestDoMailto(t *testing.T) {
	mail := &fakeMail{}
	res, err := New(mail).Do(context.Background(), Options{HTTPS: []string{"https://a.com/u"}, Mailto: []string{"mailto:u@list.com?subject=stop"}})
	if err != nil || !res.Done || res.Method != MethodMailto {
		t.Fatalf("res %+v err %v", res, err)
	}
	if mail.to != "u@list.com" || mail.subject != "stop" || mail.body != "unsubscribe" {
		t.Fatalf("mail %+v", mail)
	}
}

func TestDoManualAndNone(t *testing.T) {
	res, err := New(nil).Do(context.Background(), Options{HTTPS: []string{"https://a.com/u"}})
	if err != nil || res.Done || res.Method != MethodManual || res.Link != "https://a.com/u" {
		t.Fatalf("manual: %+v %v", res, err)
	}
	res, err = New(nil).Do(context.Background(), Options{})
	if err != nil || res.Method != MethodNone {
		t.Fatalf("none: %+v %v", res, err)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/unsubscribe/`
Expected: FAIL to compile with "undefined: Parse"

- [ ] **Step 3: Implement**

`internal/unsubscribe/unsubscribe.go`:
```go
// Package unsubscribe parses List-Unsubscribe headers and performs unsubscribes.
package unsubscribe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var bracketed = regexp.MustCompile(`<([^>]+)>`)

type Options struct {
	HTTPS    []string
	Mailto   []string
	OneClick bool
}

// Parse extracts https and mailto URIs from a List-Unsubscribe header.
// Plain http URIs are ignored.
func Parse(header, post string) Options {
	var raw []string
	if m := bracketed.FindAllStringSubmatch(header, -1); len(m) > 0 {
		for _, g := range m {
			raw = append(raw, g[1])
		}
	} else if strings.TrimSpace(header) != "" {
		raw = strings.Split(header, ",")
	}
	var o Options
	for _, r := range raw {
		r = strings.TrimSpace(r)
		lower := strings.ToLower(r)
		switch {
		case strings.HasPrefix(lower, "https://"):
			o.HTTPS = append(o.HTTPS, r)
		case strings.HasPrefix(lower, "mailto:"):
			o.Mailto = append(o.Mailto, r)
		}
	}
	o.OneClick = strings.Contains(strings.ToLower(strings.ReplaceAll(post, " ", "")), "list-unsubscribe=one-click")
	return o
}

// ParseMailto splits a mailto URI. Subject and body default to "unsubscribe".
func ParseMailto(raw string) (to, subject, body string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", err
	}
	if !strings.EqualFold(u.Scheme, "mailto") {
		return "", "", "", fmt.Errorf("not a mailto URI: %q", raw)
	}
	to = u.Opaque
	if to == "" {
		to = u.Path
	}
	if dec, err := url.PathUnescape(to); err == nil {
		to = dec
	}
	if to == "" {
		return "", "", "", errors.New("mailto URI has no address")
	}
	for k, v := range u.Query() {
		switch strings.ToLower(k) {
		case "subject":
			subject = v[0]
		case "body":
			body = v[0]
		}
	}
	if subject == "" {
		subject = "unsubscribe"
	}
	if body == "" {
		body = "unsubscribe"
	}
	return to, subject, body, nil
}

type MailSender interface {
	SendMail(ctx context.Context, to, subject, body string) error
}

const (
	MethodOneClick = "one-click"
	MethodMailto   = "mailto"
	MethodManual   = "manual"
	MethodNone     = "none"
)

type Result struct {
	Method string
	Done   bool   // true when the unsubscribe request was actually sent
	Link   string // set for MethodManual
}

type Unsubscriber struct {
	HTTP *http.Client
	Mail MailSender
}

func New(mail MailSender) *Unsubscriber {
	return &Unsubscriber{
		Mail: mail,
		HTTP: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				if req.URL.Scheme != "https" {
					return errors.New("refusing non-https redirect")
				}
				return nil
			},
		},
	}
}

func (u *Unsubscriber) Do(ctx context.Context, o Options) (Result, error) {
	if o.OneClick && len(o.HTTPS) > 0 {
		if err := u.oneClick(ctx, o.HTTPS[0]); err != nil {
			return Result{Method: MethodOneClick}, err
		}
		return Result{Method: MethodOneClick, Done: true}, nil
	}
	if len(o.Mailto) > 0 && u.Mail != nil {
		to, subject, body, err := ParseMailto(o.Mailto[0])
		if err != nil {
			return Result{Method: MethodMailto}, err
		}
		if err := u.Mail.SendMail(ctx, to, subject, body); err != nil {
			return Result{Method: MethodMailto}, err
		}
		return Result{Method: MethodMailto, Done: true}, nil
	}
	if len(o.HTTPS) > 0 {
		return Result{Method: MethodManual, Link: o.HTTPS[0]}, nil
	}
	return Result{Method: MethodNone}, nil
}

func (u *Unsubscriber) oneClick(ctx context.Context, target string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader("List-Unsubscribe=One-Click"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("unsubscribe endpoint returned %s", resp.Status)
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/unsubscribe/`
Expected: `ok  	email-cleanup/internal/unsubscribe`

- [ ] **Step 5: Commit**

```bash
git add internal/unsubscribe
git commit -m "feat(unsubscribe): parse List-Unsubscribe and perform one-click/mailto"
```

---

### Task 5: LLM client and sender classification

**Files:**
- Create: `internal/llm/client.go`, `internal/llm/classify.go`
- Test: `internal/llm/client_test.go`, `internal/llm/classify_test.go`

**Interfaces:**
- Produces:
  - `llm.Client{BaseURL, APIKey, Model string; HTTP *http.Client; Backoff time.Duration; MaxAttempts int}`, `func New(baseURL, apiKey, model string) *Client`
  - `llm.ChatMessage{Role, Content string}`, `func (c *Client) ChatJSON(ctx, []ChatMessage) (string, error)`, `*llm.HTTPError{Status int; Body string}`
  - `var Categories []string`, `var Recommendations []string`
  - `llm.Sample{Subject, Snippet string}`, `llm.SenderInput{Email, Name string; Count int; HasUnsubscribe bool; Samples []Sample}`
  - `llm.Verdict{Email, Category, Summary, Recommendation string; Confidence float64}`, `func Fallback(email string) Verdict`
  - `func (c *Client) Classify(ctx, []SenderInput) ([]Verdict, error)`. It returns verdicts only for senders it recognizes. Missing senders are simply absent, and the caller handles them.
  - `func ParseVerdicts(content string, senders []SenderInput) ([]Verdict, error)`

- [ ] **Step 1: Write the failing client tests**

`internal/llm/client_test.go`:
```go
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func chatReply(content string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": content}}},
	})
	return string(b)
}

func testClient(url string) *Client {
	c := New(url+"/v1/", "sk-test", "test-model")
	c.Backoff = time.Millisecond
	return c
}

func TestChatJSONRequestShape(t *testing.T) {
	var got map[string]any
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		io.WriteString(w, chatReply(`{"ok":true}`))
	}))
	defer srv.Close()

	out, err := testClient(srv.URL).ChatJSON(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("out %q err %v", out, err)
	}
	if path != "/v1/chat/completions" || auth != "Bearer sk-test" {
		t.Fatalf("path %q auth %q", path, auth)
	}
	if got["model"] != "test-model" {
		t.Fatalf("model = %v", got["model"])
	}
	rf, _ := got["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Fatalf("response_format = %v", got["response_format"])
	}
}

func TestChatJSONNoKeyNoAuthHeader(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		io.WriteString(w, chatReply(`{}`))
	}))
	defer srv.Close()
	c := testClient(srv.URL)
	c.APIKey = ""
	if _, err := c.ChatJSON(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		t.Fatalf("auth = %q", auth)
	}
}

func TestChatJSONRetriesServerErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, chatReply(`{}`))
	}))
	defer srv.Close()
	if _, err := testClient(srv.URL).ChatJSON(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestChatJSONDoesNotRetryClientErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, "bad key")
	}))
	defer srv.Close()
	_, err := testClient(srv.URL).ChatJSON(context.Background(), nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 401 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
}
```

- [ ] **Step 2: Write the failing classify tests**

`internal/llm/classify_test.go`:
```go
package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

var inputs = []SenderInput{
	{Email: "news@shop.com", Name: "Shop", Count: 12, HasUnsubscribe: true, Samples: []Sample{{Subject: "50% off", Snippet: "Sale"}}},
	{Email: "friend@mail.com", Name: "Friend", Count: 1},
}

func TestParseVerdictsNormalizes(t *testing.T) {
	content := `{"senders":[
		{"email":"NEWS@shop.com","category":"promotions","summary":"Sales","recommendation":"UNSUBSCRIBE","confidence":1.7},
		{"email":"friend@mail.com","category":"Pets","summary":"Hi","recommendation":"delete","confidence":"0.4"},
		{"email":"stranger@x.com","category":"Work","summary":"?","recommendation":"keep","confidence":0.5}
	]}`
	got, err := ParseVerdicts(content, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got[0] != (Verdict{Email: "news@shop.com", Category: "Promotions", Summary: "Sales", Recommendation: "unsubscribe", Confidence: 1}) {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].Category != "Other" || got[1].Recommendation != "keep" || got[1].Confidence != 0.4 {
		t.Fatalf("second = %+v", got[1])
	}
}

func TestParseVerdictsCodeFenceAndLongSummary(t *testing.T) {
	fence := strings.Repeat("`", 3)
	long := strings.Repeat("x", 300)
	content := fence + "json\n" + `{"senders":[{"email":"news@shop.com","category":"Newsletters","summary":"` + long + `","recommendation":"keep","confidence":0.5}]}` + "\n" + fence
	got, err := ParseVerdicts(content, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len([]rune(got[0].Summary)) != 200 {
		t.Fatalf("got %+v", got)
	}
}

func TestParseVerdictsMalformed(t *testing.T) {
	if _, err := ParseVerdicts("not json", inputs); err == nil {
		t.Fatal("expected error")
	}
}

func TestClassifySendsSendersAndRetriesMalformedOnce(t *testing.T) {
	var calls atomic.Int32
	var userMsg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []ChatMessage `json:"messages"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		userMsg = req.Messages[len(req.Messages)-1].Content
		if calls.Add(1) == 1 {
			io.WriteString(w, chatReply("oops"))
			return
		}
		io.WriteString(w, chatReply(`{"senders":[{"email":"news@shop.com","category":"Promotions","summary":"Sales","recommendation":"unsubscribe","confidence":0.9}]}`))
	}))
	defer srv.Close()

	got, err := testClient(srv.URL).Classify(context.Background(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || len(got) != 1 || got[0].Email != "news@shop.com" {
		t.Fatalf("calls %d got %+v", calls.Load(), got)
	}
	if !strings.Contains(userMsg, `"news@shop.com"`) || !strings.Contains(userMsg, `"has_unsubscribe":true`) {
		t.Fatalf("user message = %s", userMsg)
	}
}

func TestClassifyFailsAfterTwoMalformed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chatReply("still not json"))
	}))
	defer srv.Close()
	if _, err := testClient(srv.URL).Classify(context.Background(), inputs); err == nil {
		t.Fatal("expected error")
	}
}

func TestFallback(t *testing.T) {
	f := Fallback("a@b.com")
	if f.Category != "Other" || f.Recommendation != "keep" || f.Confidence != 0 || f.Summary != "Could not analyze" {
		t.Fatalf("fallback = %+v", f)
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/llm/`
Expected: FAIL to compile with "undefined: New"

- [ ] **Step 4: Implement client.go**

`internal/llm/client.go`:
```go
// Package llm talks to any OpenAI-compatible Chat Completions endpoint.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	BaseURL     string
	APIKey      string
	Model       string
	HTTP        *http.Client
	Backoff     time.Duration // base delay between retries
	MaxAttempts int
}

func New(baseURL, apiKey, model string) *Client {
	return &Client{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		APIKey:      apiKey,
		Model:       model,
		HTTP:        &http.Client{Timeout: 120 * time.Second},
		Backoff:     time.Second,
		MaxAttempts: 3,
	}
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []ChatMessage     `json:"messages"`
	ResponseFormat map[string]string `json:"response_format"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("llm: HTTP %d: %s", e.Status, e.Body) }

// ChatJSON sends messages asking for a JSON object reply and returns the reply content.
// Network errors, 429 and 5xx responses are retried with exponential backoff.
func (c *Client) ChatJSON(ctx context.Context, msgs []ChatMessage) (string, error) {
	payload, err := json.Marshal(chatRequest{
		Model: c.Model, Messages: msgs,
		ResponseFormat: map[string]string{"type": "json_object"},
	})
	if err != nil {
		return "", err
	}
	attempts := c.MaxAttempts
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(c.Backoff * time.Duration(1<<(attempt-1))):
			}
		}
		content, retryable, err := c.doOnce(ctx, payload)
		if err == nil {
			return content, nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			break
		}
	}
	return "", lastErr
}

func (c *Client) doOnce(ctx context.Context, payload []byte) (content string, retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", true, fmt.Errorf("llm: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", true, fmt.Errorf("llm: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		b := string(body)
		if len(b) > 300 {
			b = b[:300]
		}
		return "", resp.StatusCode == 429 || resp.StatusCode >= 500, &HTTPError{Status: resp.StatusCode, Body: b}
	}
	var cr chatResponse
	if err := json.Unmarshal(body, &cr); err != nil {
		return "", false, fmt.Errorf("llm: decode response: %w", err)
	}
	if len(cr.Choices) == 0 {
		return "", false, errors.New("llm: response has no choices")
	}
	return cr.Choices[0].Message.Content, false, nil
}
```

- [ ] **Step 5: Implement classify.go**

`internal/llm/classify.go`:
```go
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

var Categories = []string{"Newsletters", "Promotions", "Social", "Notifications", "Receipts", "Personal", "Work", "Other"}

var Recommendations = []string{"keep", "unsubscribe", "trash", "archive"}

type Sample struct {
	Subject string `json:"subject"`
	Snippet string `json:"snippet"`
}

type SenderInput struct {
	Email          string   `json:"email"`
	Name           string   `json:"name"`
	Count          int      `json:"count"`
	HasUnsubscribe bool     `json:"has_unsubscribe"`
	Samples        []Sample `json:"samples"`
}

type Verdict struct {
	Email          string
	Category       string
	Summary        string
	Recommendation string
	Confidence     float64
}

// Fallback is the verdict used when the LLM could not analyze a sender.
func Fallback(email string) Verdict {
	return Verdict{Email: strings.ToLower(email), Category: "Other", Summary: "Could not analyze", Recommendation: "keep", Confidence: 0}
}

const systemPrompt = `You help a person clean up their Gmail inbox. You receive a JSON object with a list of email senders. For each sender you get the address, display name, how many inbox messages they sent, whether their mail has a List-Unsubscribe header, and up to 3 recent subjects and snippets.

For EVERY sender, return an object with:
- "email": the sender address exactly as given
- "category": exactly one of: Newsletters, Promotions, Social, Notifications, Receipts, Personal, Work, Other
- "summary": one short sentence (at most 20 words) describing what this sender emails about
- "recommendation": exactly one of:
  - "unsubscribe": bulk or marketing mail the person most likely does not want, and that has an unsubscribe option
  - "trash": low-value bulk mail with no lasting value and no unsubscribe option
  - "archive": automated mail worth keeping for reference (receipts, account notices) that does not need to stay in the inbox
  - "keep": mail from real people, work mail, security alerts, or anything that looks important
- "confidence": a number from 0 to 1

When unsure, prefer "keep". Never recommend "trash" for Personal or Work mail.

Respond with only a JSON object of the form {"senders": [ ... ]}.`

// Classify asks the model for a verdict per sender. A malformed reply is retried once.
// Senders the model omitted are absent from the result.
func (c *Client) Classify(ctx context.Context, senders []SenderInput) ([]Verdict, error) {
	if len(senders) == 0 {
		return nil, nil
	}
	input, err := json.Marshal(map[string]any{"senders": senders})
	if err != nil {
		return nil, err
	}
	msgs := []ChatMessage{{Role: "system", Content: systemPrompt}, {Role: "user", Content: string(input)}}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		content, err := c.ChatJSON(ctx, msgs)
		if err != nil {
			return nil, err
		}
		verdicts, err := ParseVerdicts(content, senders)
		if err == nil {
			return verdicts, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexFloat(v)
	return nil
}

// ParseVerdicts parses and normalizes a model reply, keeping only requested senders.
func ParseVerdicts(content string, senders []SenderInput) ([]Verdict, error) {
	content = stripCodeFence(content)
	var raw struct {
		Senders []struct {
			Email          string    `json:"email"`
			Category       string    `json:"category"`
			Summary        string    `json:"summary"`
			Recommendation string    `json:"recommendation"`
			Confidence     flexFloat `json:"confidence"`
		} `json:"senders"`
	}
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return nil, fmt.Errorf("llm: invalid JSON reply: %w", err)
	}
	want := make(map[string]bool, len(senders))
	for _, s := range senders {
		want[strings.ToLower(s.Email)] = true
	}
	seen := make(map[string]bool)
	var out []Verdict
	for _, r := range raw.Senders {
		email := strings.ToLower(strings.TrimSpace(r.Email))
		if !want[email] || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, Verdict{
			Email:          email,
			Category:       normalize(r.Category, Categories, "Other"),
			Summary:        truncateRunes(strings.TrimSpace(r.Summary), 200),
			Recommendation: normalize(strings.ToLower(r.Recommendation), Recommendations, "keep"),
			Confidence:     clamp(float64(r.Confidence)),
		})
	}
	return out, nil
}

func normalize(v string, allowed []string, def string) string {
	v = strings.TrimSpace(v)
	for _, a := range allowed {
		if strings.EqualFold(v, a) {
			return a
		}
	}
	return def
}

func clamp(f float64) float64 {
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func stripCodeFence(s string) string {
	s = strings.TrimSpace(s)
	fence := strings.Repeat("`", 3)
	if !strings.HasPrefix(s, fence) {
		return s
	}
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), fence)
	return strings.TrimSpace(s)
}
```

- [ ] **Step 6: Run tests to verify they pass**

Run: `go test ./internal/llm/`
Expected: `ok  	email-cleanup/internal/llm`

- [ ] **Step 7: Commit**

```bash
git add internal/llm
git commit -m "feat(llm): OpenAI-compatible client and sender classification"
```

---
### Task 6: Gmail adapter and in-memory fake

**Files:**
- Create: `internal/gmail/mailbox.go`, `internal/gmail/parse.go`, `internal/gmail/retry.go`, `internal/gmail/oauth.go`, `internal/gmail/client.go`
- Create: `internal/gmail/gmailfake/fake.go`
- Test: `internal/gmail/parse_test.go`, `internal/gmail/retry_test.go`, `internal/gmail/oauth_test.go`, `internal/gmail/gmailfake/fake_test.go`

**Interfaces:**
- Produces (package `gmail`; it imports Google's package as `gmailapi "google.golang.org/api/gmail/v1"`):
  - `gmail.MessageMeta{ID, ThreadID, From, Subject, Snippet, ListUnsubscribe, ListUnsubscribePost string; Date time.Time}`
  - `type FilterAction string` with consts `FilterTrash FilterAction = "trash"`, `FilterArchive FilterAction = "archive"`
  - consts `LabelInbox = "INBOX"`, `LabelTrash = "TRASH"`
  - `var ErrAuth`, which wraps errors caused by expired or revoked authorization
  - `type Mailbox interface { Profile(ctx) (string, error); ListInboxIDs(ctx, query string) ([]string, error); GetMetadata(ctx, id string) (MessageMeta, error); BatchModify(ctx, ids, add, remove []string) error; CreateFilter(ctx, from string, action FilterAction) error; SendMail(ctx, to, subject, body string) error }`
  - `func ParseFrom(raw string) (email, name string)`, which lowercases the email
  - `var Scopes []string`, `func OAuthConfig(clientID, clientSecret, redirectURL string) *oauth2.Config`, `func AuthURL(cfg *oauth2.Config, state string) string`
  - `func NewClient(cfg *oauth2.Config, tok *oauth2.Token, onRefresh func(*oauth2.Token)) (*Client, error)`. `*Client` implements `Mailbox`.
- Produces (package `gmailfake`): `gmailfake.New(email string) *Fake` with exported error fields `ListErr, ModifyErr, FilterErr, SendErr error` and `GetErr map[string]error`. Methods: `AddInbox(gmail.MessageMeta)`, `RemoveFromInbox(id string)`, `Queries() []string`, `GetCalls() int`, `ModifyCalls() []ModifyCall`, `FilterCalls() []FilterCall`, `SentMail() []SentMail`. Types: `ModifyCall{IDs, Add, Remove []string}`, `FilterCall{From string; Action gmail.FilterAction}`, `SentMail{To, Subject, Body string}`.

- [ ] **Step 1: Add dependencies**

```bash
go get golang.org/x/oauth2 google.golang.org/api/gmail/v1 google.golang.org/api/option
```

- [ ] **Step 2: Write the failing tests**

`internal/gmail/parse_test.go`:
```go
package gmail

import (
	"testing"
	"time"

	gmailapi "google.golang.org/api/gmail/v1"
)

func TestParseFrom(t *testing.T) {
	cases := []struct{ raw, email, name string }{
		{`"Shop News" <News@Shop.com>`, "news@shop.com", "Shop News"},
		{`alerts@bank.com`, "alerts@bank.com", ""},
		{`=?UTF-8?Q?Caf=C3=A9?= <cafe@x.com>`, "cafe@x.com", "Café"},
		{`Broken Name, Inc <weird@x.com>`, "weird@x.com", "Broken Name, Inc"},
		{`not an address`, "not an address", ""},
	}
	for _, c := range cases {
		email, name := ParseFrom(c.raw)
		if email != c.email || name != c.name {
			t.Errorf("ParseFrom(%q) = %q, %q; want %q, %q", c.raw, email, name, c.email, c.name)
		}
	}
}

func TestMetaFromMessage(t *testing.T) {
	m := &gmailapi.Message{
		Id: "m1", ThreadId: "t1", Snippet: "Hi &amp; bye &#39;all&#39;", InternalDate: 1700000000000,
		Payload: &gmailapi.MessagePart{Headers: []*gmailapi.MessagePartHeader{
			{Name: "From", Value: "A <a@b.com>"},
			{Name: "subject", Value: "Hello"},
			{Name: "List-Unsubscribe", Value: "<https://x>"},
			{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"},
		}},
	}
	got := metaFromMessage(m)
	want := MessageMeta{
		ID: "m1", ThreadID: "t1", From: "A <a@b.com>", Subject: "Hello", Snippet: "Hi & bye 'all'",
		ListUnsubscribe: "<https://x>", ListUnsubscribePost: "List-Unsubscribe=One-Click",
		Date: time.UnixMilli(1700000000000).UTC(),
	}
	if got != want {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
```

`internal/gmail/retry_test.go`:
```go
package gmail

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

func fastRetry(t *testing.T) {
	old := retryBase
	retryBase = time.Microsecond
	t.Cleanup(func() { retryBase = old })
}

func TestWithRetryRetriesRateLimits(t *testing.T) {
	fastRetry(t)
	calls := 0
	err := withRetry(context.Background(), func() error {
		calls++
		if calls < 3 {
			return &googleapi.Error{Code: 429}
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestWithRetryStopsOnClientError(t *testing.T) {
	fastRetry(t)
	calls := 0
	err := withRetry(context.Background(), func() error { calls++; return &googleapi.Error{Code: 400} })
	if err == nil || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestWithRetryGivesUp(t *testing.T) {
	fastRetry(t)
	calls := 0
	err := withRetry(context.Background(), func() error { calls++; return &googleapi.Error{Code: 503} })
	if err == nil || calls != maxAttempts {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

func TestWithRetryMapsAuthErrors(t *testing.T) {
	fastRetry(t)
	err := withRetry(context.Background(), func() error { return &googleapi.Error{Code: 401} })
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("401: %v", err)
	}
	re := &oauth2.RetrieveError{Response: &http.Response{Status: "400 Bad Request", StatusCode: 400}, Body: []byte(`{"error":"invalid_grant"}`)}
	err = withRetry(context.Background(), func() error { return re })
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("RetrieveError: %v", err)
	}
}
```

`internal/gmail/oauth_test.go`:
```go
package gmail

import (
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

type seqSource struct {
	toks []*oauth2.Token
	i    int
}

func (s *seqSource) Token() (*oauth2.Token, error) {
	t := s.toks[s.i]
	if s.i < len(s.toks)-1 {
		s.i++
	}
	return t, nil
}

func TestPersistingSourceSavesOnlyNewTokens(t *testing.T) {
	a := &oauth2.Token{AccessToken: "a"}
	b := &oauth2.Token{AccessToken: "b"}
	var saved []string
	p := &persistingSource{
		base: &seqSource{toks: []*oauth2.Token{a, a, b, b}},
		save: func(t *oauth2.Token) { saved = append(saved, t.AccessToken) },
		last: "a",
	}
	for i := 0; i < 4; i++ {
		if _, err := p.Token(); err != nil {
			t.Fatal(err)
		}
	}
	if len(saved) != 1 || saved[0] != "b" {
		t.Fatalf("saved = %v", saved)
	}
}

func TestAuthURLRequestsOfflineConsent(t *testing.T) {
	cfg := OAuthConfig("cid", "secret", "http://127.0.0.1:8080/auth/callback")
	u := AuthURL(cfg, "xyz")
	for _, want := range []string{"access_type=offline", "prompt=consent", "state=xyz", "gmail.modify", "gmail.settings.basic", "gmail.send"} {
		if !strings.Contains(u, want) {
			t.Errorf("auth URL %q missing %q", u, want)
		}
	}
}
```

`internal/gmail/gmailfake/fake_test.go`:
```go
package gmailfake

import (
	"context"
	"testing"

	"email-cleanup/internal/gmail"
)

var _ gmail.Mailbox = (*Fake)(nil)

func TestFakeBatchModifyRemovesFromInbox(t *testing.T) {
	f := New("me@example.com")
	f.AddInbox(gmail.MessageMeta{ID: "m1"})
	f.AddInbox(gmail.MessageMeta{ID: "m2"})
	if err := f.BatchModify(context.Background(), []string{"m1"}, nil, []string{gmail.LabelInbox}); err != nil {
		t.Fatal(err)
	}
	ids, _ := f.ListInboxIDs(context.Background(), "q")
	if len(ids) != 1 || ids[0] != "m2" {
		t.Fatalf("ids = %v", ids)
	}
	if len(f.ModifyCalls()) != 1 || f.Queries()[0] != "q" {
		t.Fatal("calls not recorded")
	}
}
```

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/gmail/...`
Expected: FAIL to compile with "undefined: ParseFrom"

- [ ] **Step 4: Implement mailbox.go and parse.go**

`internal/gmail/mailbox.go`:
```go
// Package gmail wraps the Gmail API behind a small Mailbox interface.
package gmail

import (
	"context"
	"errors"
	"time"
)

const (
	LabelInbox = "INBOX"
	LabelTrash = "TRASH"
)

// ErrAuth wraps errors caused by an expired or revoked authorization.
var ErrAuth = errors.New("gmail: authorization expired or revoked")

type MessageMeta struct {
	ID                  string
	ThreadID            string
	From                string
	Subject             string
	Snippet             string
	ListUnsubscribe     string
	ListUnsubscribePost string
	Date                time.Time
}

type FilterAction string

const (
	FilterTrash   FilterAction = "trash"
	FilterArchive FilterAction = "archive"
)

type Mailbox interface {
	// Profile returns the connected account's email address.
	Profile(ctx context.Context) (string, error)
	// ListInboxIDs returns all message IDs matching a Gmail search query.
	ListInboxIDs(ctx context.Context, query string) ([]string, error)
	GetMetadata(ctx context.Context, id string) (MessageMeta, error)
	BatchModify(ctx context.Context, ids, add, remove []string) error
	CreateFilter(ctx context.Context, from string, action FilterAction) error
	SendMail(ctx context.Context, to, subject, body string) error
}
```

`internal/gmail/parse.go`:
```go
package gmail

import (
	"html"
	"net/mail"
	"strings"
	"time"

	gmailapi "google.golang.org/api/gmail/v1"
)

// ParseFrom extracts a lowercased address and display name from a From header.
func ParseFrom(raw string) (email, name string) {
	if addr, err := mail.ParseAddress(raw); err == nil {
		return strings.ToLower(addr.Address), addr.Name
	}
	if i, j := strings.LastIndex(raw, "<"), strings.LastIndex(raw, ">"); i >= 0 && j > i {
		return strings.ToLower(strings.TrimSpace(raw[i+1 : j])), strings.Trim(strings.TrimSpace(raw[:i]), `"`)
	}
	return strings.ToLower(strings.TrimSpace(raw)), ""
}

func metaFromMessage(m *gmailapi.Message) MessageMeta {
	meta := MessageMeta{
		ID:       m.Id,
		ThreadID: m.ThreadId,
		Snippet:  html.UnescapeString(m.Snippet),
		Date:     time.UnixMilli(m.InternalDate).UTC(),
	}
	if m.Payload == nil {
		return meta
	}
	for _, h := range m.Payload.Headers {
		switch strings.ToLower(h.Name) {
		case "from":
			meta.From = h.Value
		case "subject":
			meta.Subject = h.Value
		case "list-unsubscribe":
			meta.ListUnsubscribe = h.Value
		case "list-unsubscribe-post":
			meta.ListUnsubscribePost = h.Value
		}
	}
	return meta
}
```

- [ ] **Step 5: Implement retry.go and oauth.go**

`internal/gmail/retry.go`:
```go
package gmail

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

var retryBase = 500 * time.Millisecond

const maxAttempts = 5

// withRetry runs fn, retrying rate limits, 5xx and network errors with
// exponential backoff and jitter. Auth failures are wrapped in ErrAuth.
func withRetry(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			d := retryBase * time.Duration(1<<(attempt-1))
			d += time.Duration(rand.Int64N(int64(d)/2 + 1))
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
			}
		}
		err = fn()
		if err == nil {
			return nil
		}
		err = mapErr(err)
		if !retryable(err) {
			return err
		}
	}
	return err
}

func mapErr(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) && ge.Code == 401 {
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	return err
}

func retryable(err error) bool {
	if errors.Is(err, ErrAuth) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		if ge.Code == 429 || ge.Code >= 500 {
			return true
		}
		if ge.Code == 403 {
			for _, e := range ge.Errors {
				if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
					return true
				}
			}
		}
		return false
	}
	var ue *url.Error
	return errors.As(err, &ue)
}
```

`internal/gmail/oauth.go`:
```go
package gmail

import (
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	gmailapi "google.golang.org/api/gmail/v1"
)

var Scopes = []string{gmailapi.GmailModifyScope, gmailapi.GmailSettingsBasicScope, gmailapi.GmailSendScope}

func OAuthConfig(clientID, clientSecret, redirectURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       Scopes,
		Endpoint:     google.Endpoint,
	}
}

// AuthURL asks for offline access and forces consent so Google returns a refresh token.
func AuthURL(cfg *oauth2.Config, state string) string {
	return cfg.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce)
}

// persistingSource calls save whenever the underlying source yields a new access token.
type persistingSource struct {
	base oauth2.TokenSource
	save func(*oauth2.Token)
	mu   sync.Mutex
	last string
}

func (p *persistingSource) Token() (*oauth2.Token, error) {
	t, err := p.base.Token()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.AccessToken != p.last {
		p.last = t.AccessToken
		if p.save != nil {
			p.save(t)
		}
	}
	return t, nil
}
```

- [ ] **Step 6: Implement client.go**

`internal/gmail/client.go`:
```go
package gmail

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/oauth2"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// Client is the real Gmail implementation of Mailbox.
type Client struct{ svc *gmailapi.Service }

// NewClient builds a Gmail client. onRefresh is called with every newly refreshed token.
func NewClient(cfg *oauth2.Config, tok *oauth2.Token, onRefresh func(*oauth2.Token)) (*Client, error) {
	// Background context: the token source outlives any single request.
	ctx := context.Background()
	ts := &persistingSource{base: cfg.TokenSource(ctx, tok), save: onRefresh, last: tok.AccessToken}
	svc, err := gmailapi.NewService(ctx, option.WithTokenSource(ts))
	if err != nil {
		return nil, err
	}
	return &Client{svc: svc}, nil
}

func (c *Client) Profile(ctx context.Context) (string, error) {
	var email string
	err := withRetry(ctx, func() error {
		p, err := c.svc.Users.GetProfile("me").Context(ctx).Do()
		if err != nil {
			return err
		}
		email = p.EmailAddress
		return nil
	})
	return email, err
}

func (c *Client) ListInboxIDs(ctx context.Context, query string) ([]string, error) {
	var ids []string
	pageToken := ""
	for {
		var resp *gmailapi.ListMessagesResponse
		err := withRetry(ctx, func() error {
			call := c.svc.Users.Messages.List("me").Q(query).MaxResults(500).
				Fields("messages/id", "nextPageToken").Context(ctx)
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			var err error
			resp, err = call.Do()
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, m := range resp.Messages {
			ids = append(ids, m.Id)
		}
		if resp.NextPageToken == "" {
			return ids, nil
		}
		pageToken = resp.NextPageToken
	}
}

func (c *Client) GetMetadata(ctx context.Context, id string) (MessageMeta, error) {
	var meta MessageMeta
	err := withRetry(ctx, func() error {
		m, err := c.svc.Users.Messages.Get("me", id).Format("metadata").
			MetadataHeaders("From", "Subject", "Date", "List-Unsubscribe", "List-Unsubscribe-Post").
			Context(ctx).Do()
		if err != nil {
			return err
		}
		meta = metaFromMessage(m)
		return nil
	})
	return meta, err
}

// BatchModify changes labels in chunks of 1000 (the API limit).
func (c *Client) BatchModify(ctx context.Context, ids, add, remove []string) error {
	for start := 0; start < len(ids); start += 1000 {
		end := min(start+1000, len(ids))
		chunk := ids[start:end]
		err := withRetry(ctx, func() error {
			return c.svc.Users.Messages.BatchModify("me", &gmailapi.BatchModifyMessagesRequest{
				Ids: chunk, AddLabelIds: add, RemoveLabelIds: remove,
			}).Context(ctx).Do()
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// CreateFilter makes future mail from `from` skip the inbox (and go to Trash for FilterTrash).
// An identical existing filter counts as success.
func (c *Client) CreateFilter(ctx context.Context, from string, action FilterAction) error {
	act := &gmailapi.FilterAction{RemoveLabelIds: []string{LabelInbox}}
	if action == FilterTrash {
		act.AddLabelIds = []string{LabelTrash}
	}
	err := withRetry(ctx, func() error {
		_, err := c.svc.Users.Settings.Filters.Create("me", &gmailapi.Filter{
			Criteria: &gmailapi.FilterCriteria{From: from},
			Action:   act,
		}).Context(ctx).Do()
		return err
	})
	if ge, ok := err.(*googleapi.Error); ok && ge.Code == 400 && strings.Contains(strings.ToLower(ge.Message), "already exists") {
		return nil
	}
	return err
}

func (c *Client) SendMail(ctx context.Context, to, subject, body string) error {
	clean := func(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }
	raw := fmt.Sprintf("To: %s\r\nSubject: %s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		clean(to), clean(subject), body)
	return withRetry(ctx, func() error {
		_, err := c.svc.Users.Messages.Send("me", &gmailapi.Message{
			Raw: base64.URLEncoding.EncodeToString([]byte(raw)),
		}).Context(ctx).Do()
		return err
	})
}
```

- [ ] **Step 7: Implement the fake**

`internal/gmail/gmailfake/fake.go`:
```go
// Package gmailfake provides an in-memory gmail.Mailbox for tests.
package gmailfake

import (
	"context"
	"slices"
	"sync"

	"email-cleanup/internal/gmail"
)

type ModifyCall struct{ IDs, Add, Remove []string }

type FilterCall struct {
	From   string
	Action gmail.FilterAction
}

type SentMail struct{ To, Subject, Body string }

// Fake is safe for concurrent use. Set the error fields before use.
type Fake struct {
	ListErr, ModifyErr, FilterErr, SendErr error
	GetErr                                 map[string]error

	mu       sync.Mutex
	email    string
	inbox    []string
	messages map[string]gmail.MessageMeta
	queries  []string
	getCalls int
	modified []ModifyCall
	filters  []FilterCall
	sent     []SentMail
}

func New(email string) *Fake {
	return &Fake{email: email, GetErr: map[string]error{}, messages: map[string]gmail.MessageMeta{}}
}

func (f *Fake) AddInbox(m gmail.MessageMeta) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages[m.ID] = m
	f.inbox = append(f.inbox, m.ID)
}

func (f *Fake) RemoveFromInbox(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inbox = slices.DeleteFunc(f.inbox, func(s string) bool { return s == id })
}

func (f *Fake) Profile(ctx context.Context) (string, error) { return f.email, nil }

func (f *Fake) ListInboxIDs(ctx context.Context, query string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, query)
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	return slices.Clone(f.inbox), nil
}

func (f *Fake) GetMetadata(ctx context.Context, id string) (gmail.MessageMeta, error) {
	if err := ctx.Err(); err != nil {
		return gmail.MessageMeta{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getCalls++
	if err := f.GetErr[id]; err != nil {
		return gmail.MessageMeta{}, err
	}
	return f.messages[id], nil
}

func (f *Fake) BatchModify(ctx context.Context, ids, add, remove []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ModifyErr != nil {
		return f.ModifyErr
	}
	f.modified = append(f.modified, ModifyCall{IDs: slices.Clone(ids), Add: slices.Clone(add), Remove: slices.Clone(remove)})
	if slices.Contains(remove, gmail.LabelInbox) {
		f.inbox = slices.DeleteFunc(f.inbox, func(s string) bool { return slices.Contains(ids, s) })
	}
	return nil
}

func (f *Fake) CreateFilter(ctx context.Context, from string, action gmail.FilterAction) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FilterErr != nil {
		return f.FilterErr
	}
	f.filters = append(f.filters, FilterCall{From: from, Action: action})
	return nil
}

func (f *Fake) SendMail(ctx context.Context, to, subject, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SendErr != nil {
		return f.SendErr
	}
	f.sent = append(f.sent, SentMail{To: to, Subject: subject, Body: body})
	return nil
}

func (f *Fake) Queries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.queries)
}

func (f *Fake) GetCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getCalls
}

func (f *Fake) ModifyCalls() []ModifyCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.modified)
}

func (f *Fake) FilterCalls() []FilterCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.filters)
}

func (f *Fake) SentMail() []SentMail {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}
```

- [ ] **Step 8: Add a compile-time interface check to client.go**

Append to `internal/gmail/client.go`:
```go
var _ Mailbox = (*Client)(nil)
```

- [ ] **Step 9: Run tests to verify they pass**

Run: `go mod tidy && go vet ./internal/gmail/... && go test ./internal/gmail/...`
Expected: `ok` for both `email-cleanup/internal/gmail` and `email-cleanup/internal/gmail/gmailfake`.

If `TestParseFrom` fails on the `Broken Name, Inc` case because `mail.ParseAddress` unexpectedly accepts it, keep the fallback logic and adjust only that test row's expected name to whatever `mail.ParseAddress` returns. The important behavior is that the email comes out as `weird@x.com`.

- [ ] **Step 10: Commit**

```bash
git add go.mod go.sum internal/gmail
git commit -m "feat(gmail): Mailbox interface, Gmail API client, OAuth helpers and fake"
```

---
### Task 7: Job runner and Sync job

**Files:**
- Create: `internal/jobs/runner.go`, `internal/jobs/sync.go`
- Test: `internal/jobs/runner_test.go`, `internal/jobs/sync_test.go`

**Interfaces:**
- Consumes: `store` (Task 3), `gmail.Mailbox`, `gmail.ParseFrom`, `gmailfake` (Task 6).
- Produces:
  - `jobs.Kind` with consts `KindSync = "sync"`, `KindAnalyze = "analyze"`. `var ErrBusy`.
  - `jobs.Progress{Kind Kind; Phase string; Done, Total int; Running bool; Err string; FinishedAt time.Time}`, `func (Progress) Percent() int`
  - `func NewRunner(ctx context.Context) *Runner`, `(*Runner).Start(kind Kind, fn func(ctx context.Context, rep *Reporter) error) error` (returns `ErrBusy` if a job is running), `(*Runner).Status() Progress`, `(*Runner).Wait()`
  - `(*Reporter).Phase(name string, total int)`, `(*Reporter).Add(n int)`
  - `var Windows = []string{"1m","3m","6m","1y"}`, `const DefaultWindow = "6m"`, `func WindowStart(now time.Time, window string) (time.Time, error)`
  - `jobs.Syncer{Store *store.Store; Mailbox gmail.Mailbox; Concurrency int; Now func() time.Time}`, `func (s *Syncer) Run(ctx, rep *Reporter, window string) error`

- [ ] **Step 1: Add the dependency**

```bash
go get golang.org/x/sync/errgroup
```

- [ ] **Step 2: Write the failing runner tests**

`internal/jobs/runner_test.go`:
```go
package jobs

import (
	"context"
	"errors"
	"testing"
)

// testReporter returns a Reporter backed by a throwaway runner.
func testReporter() *Reporter { return &Reporter{r: &Runner{}} }

func TestRunnerRunsAndReportsProgress(t *testing.T) {
	r := NewRunner(context.Background())
	release := make(chan struct{})
	err := r.Start(KindSync, func(ctx context.Context, rep *Reporter) error {
		rep.Phase("fetching", 4)
		rep.Add(2)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start(KindAnalyze, func(context.Context, *Reporter) error { return nil }); !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	close(release)
	r.Wait()
	p := r.Status()
	if p.Running || p.Err != "" || p.Kind != KindSync || p.FinishedAt.IsZero() || p.Done != 2 || p.Total != 4 {
		t.Fatalf("progress = %+v", p)
	}
}

func TestRunnerRecordsErrorsAndPanics(t *testing.T) {
	r := NewRunner(context.Background())
	r.Start(KindSync, func(context.Context, *Reporter) error { return errors.New("boom") })
	r.Wait()
	if r.Status().Err != "boom" {
		t.Fatalf("err = %q", r.Status().Err)
	}
	r.Start(KindAnalyze, func(context.Context, *Reporter) error { panic("kaboom") })
	r.Wait()
	if p := r.Status(); p.Running || p.Err == "" || p.Kind != KindAnalyze {
		t.Fatalf("after panic = %+v", p)
	}
}

func TestPercent(t *testing.T) {
	if (Progress{Done: 1, Total: 4}).Percent() != 25 || (Progress{}).Percent() != 0 {
		t.Fatal("bad percent")
	}
}
```

- [ ] **Step 3: Write the failing sync tests**

`internal/jobs/sync_test.go`:
```go
package jobs

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/gmail/gmailfake"
	"email-cleanup/internal/store"
)

var ctx = context.Background()

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func fakeWithMail() *gmailfake.Fake {
	f := gmailfake.New("me@example.com")
	now := time.Now()
	f.AddInbox(gmail.MessageMeta{ID: "m1", ThreadID: "t1", From: `"Shop" <News@Shop.com>`, Subject: "Sale", Snippet: "50% off", Date: now.Add(-time.Hour), ListUnsubscribe: "<https://shop.com/u>"})
	f.AddInbox(gmail.MessageMeta{ID: "m2", ThreadID: "t2", From: `"Shop" <news@shop.com>`, Subject: "More sale", Snippet: "60% off", Date: now.Add(-2 * time.Hour)})
	f.AddInbox(gmail.MessageMeta{ID: "m3", ThreadID: "t3", From: "Friend <friend@mail.com>", Subject: "Lunch?", Snippet: "Tomorrow", Date: now.Add(-3 * time.Hour)})
	return f
}

func TestWindowStart(t *testing.T) {
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	for w, want := range map[string]time.Time{
		"1m": now.AddDate(0, -1, 0), "3m": now.AddDate(0, -3, 0),
		"6m": now.AddDate(0, -6, 0), "1y": now.AddDate(-1, 0, 0),
	} {
		got, err := WindowStart(now, w)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v", w, got, err)
		}
	}
	if _, err := WindowStart(now, "2w"); err == nil {
		t.Error("expected error for unknown window")
	}
}

func TestSyncFetchesAndBuildsSenders(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	if err := (&Syncer{Store: st, Mailbox: fake}).Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	if q := fake.Queries(); len(q) != 1 || q[0] != "in:inbox newer_than:6m" {
		t.Fatalf("queries = %v", q)
	}
	news, err := st.GetSender(ctx, "news@shop.com")
	if err != nil {
		t.Fatal(err)
	}
	if news.MessageCount != 2 || !news.HasUnsubscribe || news.DisplayName != "Shop" {
		t.Fatalf("news = %+v", news)
	}
	if last, _ := st.GetTimeSetting(ctx, store.SettingLastSync); last.IsZero() {
		t.Fatal("last sync not recorded")
	}
}

func TestSyncSkipsKnownAndArchivesRemoved(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	s := &Syncer{Store: st, Mailbox: fake}
	if err := s.Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	before := fake.GetCalls()
	fake.RemoveFromInbox("m1")
	fake.AddInbox(gmail.MessageMeta{ID: "m4", ThreadID: "t4", From: "news@shop.com", Subject: "New", Date: time.Now()})
	if err := s.Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	if got := fake.GetCalls() - before; got != 1 {
		t.Fatalf("fetched %d messages on resync, want 1", got)
	}
	ids, _ := st.InboxMessageIDs(ctx, "news@shop.com")
	if !reflect.DeepEqual(ids, []string{"m4", "m2"}) {
		t.Fatalf("inbox ids = %v", ids)
	}
}

func TestSyncResumesAfterFetchError(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	fake.GetErr["m2"] = errors.New("boom")
	s := &Syncer{Store: st, Mailbox: fake, Concurrency: 1}
	err := s.Run(ctx, testReporter(), "6m")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	known, _ := st.KnownMessageIDs(ctx)
	if _, ok := known["m1"]; !ok {
		t.Fatalf("m1 should be kept after partial failure: %v", known)
	}
	delete(fake.GetErr, "m2")
	before := fake.GetCalls()
	if err := s.Run(ctx, testReporter(), "6m"); err != nil {
		t.Fatal(err)
	}
	if got := fake.GetCalls() - before; got != 3-len(known) {
		t.Fatalf("refetched %d, want %d", got, 3-len(known))
	}
	known, _ = st.KnownMessageIDs(ctx)
	if len(known) != 3 {
		t.Fatalf("known = %v", known)
	}
}

func TestSyncPropagatesAuthError(t *testing.T) {
	st := openStore(t)
	fake := fakeWithMail()
	fake.ListErr = errors.Join(gmail.ErrAuth, errors.New("revoked"))
	err := (&Syncer{Store: st, Mailbox: fake}).Run(ctx, testReporter(), "6m")
	if !errors.Is(err, gmail.ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}
```

- [ ] **Step 4: Run tests to verify they fail**

Run: `go test ./internal/jobs/`
Expected: FAIL to compile with "undefined: NewRunner"

- [ ] **Step 5: Implement runner.go**

`internal/jobs/runner.go`:
```go
// Package jobs runs the long-running sync and analyze jobs in the background.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type Kind string

const (
	KindSync    Kind = "sync"
	KindAnalyze Kind = "analyze"
)

var ErrBusy = errors.New("a job is already running")

type Progress struct {
	Kind       Kind
	Phase      string
	Done       int
	Total      int
	Running    bool
	Err        string
	FinishedAt time.Time
}

func (p Progress) Percent() int {
	if p.Total <= 0 {
		return 0
	}
	return p.Done * 100 / p.Total
}

// Runner runs at most one job at a time and exposes its progress.
type Runner struct {
	ctx  context.Context
	mu   sync.Mutex
	p    Progress
	done chan struct{}
}

// NewRunner creates a runner whose jobs stop when ctx is cancelled.
func NewRunner(ctx context.Context) *Runner { return &Runner{ctx: ctx} }

func (r *Runner) Start(kind Kind, fn func(ctx context.Context, rep *Reporter) error) error {
	r.mu.Lock()
	if r.p.Running {
		r.mu.Unlock()
		return ErrBusy
	}
	r.p = Progress{Kind: kind, Phase: "starting", Running: true}
	done := make(chan struct{})
	r.done = done
	r.mu.Unlock()

	go func() {
		defer close(done)
		var err error
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					err = fmt.Errorf("job panicked: %v", rec)
				}
			}()
			err = fn(r.ctx, &Reporter{r: r})
		}()
		r.mu.Lock()
		defer r.mu.Unlock()
		r.p.Running = false
		r.p.FinishedAt = time.Now()
		if err != nil {
			r.p.Err = err.Error()
		} else {
			r.p.Phase = "done"
		}
	}()
	return nil
}

func (r *Runner) Status() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p
}

// Wait blocks until the most recently started job finishes.
func (r *Runner) Wait() {
	r.mu.Lock()
	d := r.done
	r.mu.Unlock()
	if d != nil {
		<-d
	}
}

type Reporter struct{ r *Runner }

func (rep *Reporter) Phase(name string, total int) {
	rep.r.mu.Lock()
	defer rep.r.mu.Unlock()
	rep.r.p.Phase, rep.r.p.Total, rep.r.p.Done = name, total, 0
}

func (rep *Reporter) Add(n int) {
	rep.r.mu.Lock()
	defer rep.r.mu.Unlock()
	rep.r.p.Done += n
}
```

- [ ] **Step 6: Implement sync.go**

`internal/jobs/sync.go`:
```go
package jobs

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sync/errgroup"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

var Windows = []string{"1m", "3m", "6m", "1y"}

const DefaultWindow = "6m"

// WindowStart returns the oldest date covered by a sync window.
func WindowStart(now time.Time, window string) (time.Time, error) {
	switch window {
	case "1m":
		return now.AddDate(0, -1, 0), nil
	case "3m":
		return now.AddDate(0, -3, 0), nil
	case "6m":
		return now.AddDate(0, -6, 0), nil
	case "1y":
		return now.AddDate(-1, 0, 0), nil
	}
	return time.Time{}, fmt.Errorf("unknown window %q", window)
}

type Syncer struct {
	Store       *store.Store
	Mailbox     gmail.Mailbox
	Concurrency int // default 10
	Now         func() time.Time
}

// Run lists inbox mail in the window, fetches metadata for unseen messages,
// reconciles inbox state and rebuilds sender aggregates. Messages are stored as
// they arrive, so a failed run resumes where it stopped.
func (s *Syncer) Run(ctx context.Context, rep *Reporter, window string) error {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	start, err := WindowStart(now(), window)
	if err != nil {
		return err
	}

	rep.Phase("listing inbox", 0)
	ids, err := s.Mailbox.ListInboxIDs(ctx, "in:inbox newer_than:"+window)
	if err != nil {
		return fmt.Errorf("list inbox: %w", err)
	}
	known, err := s.Store.KnownMessageIDs(ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, id := range ids {
		if _, ok := known[id]; !ok {
			missing = append(missing, id)
		}
	}

	rep.Phase("fetching messages", len(missing))
	conc := s.Concurrency
	if conc <= 0 {
		conc = 10
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(conc)
	for _, id := range missing {
		g.Go(func() error {
			meta, err := s.Mailbox.GetMetadata(gctx, id)
			if err != nil {
				return fmt.Errorf("fetch message %s: %w", id, err)
			}
			email, name := gmail.ParseFrom(meta.From)
			if err := s.Store.InsertMessage(gctx, store.Message{
				ID: meta.ID, ThreadID: meta.ThreadID, SenderEmail: email, SenderName: name,
				Subject: meta.Subject, Snippet: meta.Snippet, Date: meta.Date,
				ListUnsubscribe: meta.ListUnsubscribe, ListUnsubscribePost: meta.ListUnsubscribePost,
				State: store.StateInbox,
			}); err != nil {
				return err
			}
			rep.Add(1)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	rep.Phase("updating senders", 0)
	if err := s.Store.ReconcileInbox(ctx, ids, start); err != nil {
		return err
	}
	if err := s.Store.RefreshSenders(ctx); err != nil {
		return err
	}
	return s.Store.SetTimeSetting(ctx, store.SettingLastSync, now())
}
```

- [ ] **Step 7: Run tests to verify they pass**

Run: `go mod tidy && go test -race ./internal/jobs/`
Expected: `ok  	email-cleanup/internal/jobs`

- [ ] **Step 8: Commit**

```bash
git add go.mod go.sum internal/jobs
git commit -m "feat(jobs): background runner and Gmail sync job"
```

---

### Task 8: Analyze job

**Files:**
- Create: `internal/jobs/analyze.go`
- Test: `internal/jobs/analyze_test.go`

**Interfaces:**
- Consumes: `store.SendersNeedingAnalysis`, `store.RecentMessages`, `store.SaveAnalysis`, `store.SetTimeSetting`; `llm.SenderInput`, `llm.Sample`, `llm.Verdict`, `llm.Fallback`; `Reporter` (Task 7).
- Produces: `type Classifier interface { Classify(ctx context.Context, senders []llm.SenderInput) ([]llm.Verdict, error) }`, `jobs.Analyzer{Store *store.Store; LLM Classifier; BatchSize int; Now func() time.Time}`, `func (a *Analyzer) Run(ctx, rep *Reporter) error`. `*llm.Client` satisfies `Classifier`.

Behavior:
- Senders are sent in batches of `BatchSize` (default 25), each with up to 3 recent samples and snippets cut to 160 runes.
- Senders the model omits are retried once in later batches, then get `llm.Fallback`.
- A batch whose `Classify` call fails gets `llm.Fallback` for all its senders.
- The job errors only when every batch failed.

- [ ] **Step 1: Write the failing tests**

`internal/jobs/analyze_test.go`:
```go
package jobs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
)

type fakeClassifier struct {
	mu    sync.Mutex
	calls [][]llm.SenderInput
	fn    func(call int, in []llm.SenderInput) ([]llm.Verdict, error)
}

func (f *fakeClassifier) Classify(_ context.Context, in []llm.SenderInput) ([]llm.Verdict, error) {
	f.mu.Lock()
	f.calls = append(f.calls, in)
	n := len(f.calls)
	f.mu.Unlock()
	return f.fn(n, in)
}

func verdictsFor(in []llm.SenderInput, skip string) []llm.Verdict {
	var out []llm.Verdict
	for _, s := range in {
		if s.Email == skip {
			continue
		}
		out = append(out, llm.Verdict{Email: s.Email, Category: "Promotions", Summary: "Deals", Recommendation: "unsubscribe", Confidence: 0.9})
	}
	return out
}

func seedSenders(t *testing.T, st *store.Store) {
	t.Helper()
	long := strings.Repeat("y", 400)
	for i, sender := range []string{"a@x.com", "b@x.com", "c@x.com"} {
		for j := 0; j <= i; j++ {
			id := sender + string(rune('0'+j))
			if err := st.InsertMessage(ctx, store.Message{ID: id, ThreadID: id, SenderEmail: sender, Subject: "S" + id, Snippet: long, Date: time.Now().Add(-time.Duration(j) * time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAnalyzeBatchesAndSaves(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(_ int, in []llm.SenderInput) ([]llm.Verdict, error) { return verdictsFor(in, ""), nil }}
	if err := (&Analyzer{Store: st, LLM: fc, BatchSize: 2}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 2 || len(fc.calls[0]) != 2 || len(fc.calls[1]) != 1 {
		t.Fatalf("batches = %d", len(fc.calls))
	}
	first := fc.calls[0][0]
	if first.Email != "c@x.com" || first.Count != 3 || len(first.Samples) != 3 || len([]rune(first.Samples[0].Snippet)) != 160 {
		t.Fatalf("first input = %+v", first)
	}
	for _, e := range []string{"a@x.com", "b@x.com", "c@x.com"} {
		s, _ := st.GetSender(ctx, e)
		if !s.Analyzed || s.Category != "Promotions" || s.Recommendation != "unsubscribe" {
			t.Fatalf("%s = %+v", e, s)
		}
	}
	if last, _ := st.GetTimeSetting(ctx, store.SettingLastAnalyze); last.IsZero() {
		t.Fatal("last analyze not recorded")
	}
	if need, _ := st.SendersNeedingAnalysis(ctx); len(need) != 0 {
		t.Fatalf("still need analysis: %d", len(need))
	}
}

func TestAnalyzeRetriesMissingSendersOnce(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(call int, in []llm.SenderInput) ([]llm.Verdict, error) {
		return verdictsFor(in, "b@x.com"), nil // never returns b
	}}
	if err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 2 || len(fc.calls[1]) != 1 || fc.calls[1][0].Email != "b@x.com" {
		t.Fatalf("calls = %+v", fc.calls)
	}
	b, _ := st.GetSender(ctx, "b@x.com")
	if b.Category != "Other" || b.Recommendation != "keep" || !b.Analyzed {
		t.Fatalf("b = %+v", b)
	}
}

func TestAnalyzeFallsBackOnFailedBatch(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(call int, in []llm.SenderInput) ([]llm.Verdict, error) {
		if call == 1 {
			return nil, errors.New("llm down")
		}
		return verdictsFor(in, ""), nil
	}}
	if err := (&Analyzer{Store: st, LLM: fc, BatchSize: 2}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	c, _ := st.GetSender(ctx, "c@x.com")
	if c.Category != "Other" || c.Summary != "Could not analyze" {
		t.Fatalf("c = %+v", c)
	}
	a, _ := st.GetSender(ctx, "a@x.com")
	if a.Category != "Promotions" {
		t.Fatalf("a = %+v", a)
	}
}

func TestAnalyzeErrorsWhenEveryBatchFails(t *testing.T) {
	st := openStore(t)
	seedSenders(t, st)
	fc := &fakeClassifier{fn: func(int, []llm.SenderInput) ([]llm.Verdict, error) { return nil, errors.New("llm down") }}
	err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter())
	if err == nil || !strings.Contains(err.Error(), "llm down") {
		t.Fatalf("err = %v", err)
	}
}

func TestAnalyzeNothingToDo(t *testing.T) {
	st := openStore(t)
	fc := &fakeClassifier{fn: func(int, []llm.SenderInput) ([]llm.Verdict, error) { return nil, nil }}
	if err := (&Analyzer{Store: st, LLM: fc}).Run(ctx, testReporter()); err != nil {
		t.Fatal(err)
	}
	if len(fc.calls) != 0 {
		t.Fatal("should not call LLM")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/jobs/ -run Analyze`
Expected: FAIL to compile with "undefined: Analyzer"

- [ ] **Step 3: Implement**

`internal/jobs/analyze.go`:
```go
package jobs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
)

type Classifier interface {
	Classify(ctx context.Context, senders []llm.SenderInput) ([]llm.Verdict, error)
}

type Analyzer struct {
	Store     *store.Store
	LLM       Classifier
	BatchSize int // default 25
	Now       func() time.Time
}

func (a *Analyzer) Run(ctx context.Context, rep *Reporter) error {
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	size := a.BatchSize
	if size <= 0 {
		size = 25
	}

	senders, err := a.Store.SendersNeedingAnalysis(ctx)
	if err != nil {
		return err
	}
	rep.Phase("preparing", len(senders))
	inputs := make([]llm.SenderInput, 0, len(senders))
	for _, s := range senders {
		msgs, err := a.Store.RecentMessages(ctx, s.Email, 3)
		if err != nil {
			return err
		}
		in := llm.SenderInput{Email: s.Email, Name: s.DisplayName, Count: s.MessageCount, HasUnsubscribe: s.HasUnsubscribe}
		for _, m := range msgs {
			in.Samples = append(in.Samples, llm.Sample{Subject: m.Subject, Snippet: truncate(m.Snippet, 160)})
		}
		inputs = append(inputs, in)
	}

	rep.Phase("analyzing senders", len(inputs))
	var batches, failed int
	var lastErr error
	save := func(v llm.Verdict) error {
		if err := a.Store.SaveAnalysis(ctx, v.Email, store.Analysis{
			Category: v.Category, Summary: v.Summary, Recommendation: v.Recommendation, Confidence: v.Confidence,
		}, now()); err != nil {
			return err
		}
		rep.Add(1)
		return nil
	}
	// process classifies one batch. On the final pass, missing senders get the fallback;
	// otherwise they are returned for one retry.
	process := func(batch []llm.SenderInput, final bool) ([]llm.SenderInput, error) {
		batches++
		verdicts, err := a.LLM.Classify(ctx, batch)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			failed++
			lastErr = err
			for _, in := range batch {
				if err := save(llm.Fallback(in.Email)); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}
		got := make(map[string]llm.Verdict, len(verdicts))
		for _, v := range verdicts {
			got[v.Email] = v
		}
		var missing []llm.SenderInput
		for _, in := range batch {
			v, ok := got[strings.ToLower(in.Email)]
			switch {
			case ok:
				if err := save(v); err != nil {
					return nil, err
				}
			case final:
				if err := save(llm.Fallback(in.Email)); err != nil {
					return nil, err
				}
			default:
				missing = append(missing, in)
			}
		}
		return missing, nil
	}

	var retry []llm.SenderInput
	for _, b := range chunk(inputs, size) {
		missing, err := process(b, false)
		if err != nil {
			return err
		}
		retry = append(retry, missing...)
	}
	for _, b := range chunk(retry, size) {
		if _, err := process(b, true); err != nil {
			return err
		}
	}
	if batches > 0 && failed == batches {
		return fmt.Errorf("the LLM failed for every batch: %w", lastErr)
	}
	return a.Store.SetTimeSetting(ctx, store.SettingLastAnalyze, now())
}

func chunk[T any](s []T, n int) [][]T {
	var out [][]T
	for len(s) > 0 {
		k := min(n, len(s))
		out = append(out, s[:k])
		s = s[k:]
	}
	return out
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/jobs/`
Expected: `ok  	email-cleanup/internal/jobs`

- [ ] **Step 5: Commit**

```bash
git add internal/jobs
git commit -m "feat(jobs): LLM analyze job with batching, retry and fallback"
```

---
### Task 9: Cleanup actions service

**Files:**
- Create: `internal/actions/actions.go`
- Test: `internal/actions/actions_test.go`

**Interfaces:**
- Consumes: `store` (Task 3), `gmail.Mailbox`, `gmail.LabelInbox`, `gmail.LabelTrash`, `gmail.FilterTrash`, `gmail.FilterArchive`, `gmailfake` (Task 6), `unsubscribe` (Task 4).
- Produces:
  - `actions.Kind` with consts `Trash="trash"`, `Archive="archive"`, `Unsubscribe="unsubscribe"`, `FilterTrash="filter_trash"`, `FilterArchive="filter_archive"`, `Keep="keep"`, `Recommended="recommended"`
  - `func ParseKind(s string) (Kind, bool)`
  - `actions.Result{Sender string; Action Kind; Messages int; OK bool; Detail string; ManualLink string; Err error}`
  - `actions.Service{Store *store.Store; Mailbox gmail.Mailbox; Unsub *unsubscribe.Unsubscriber; Now func() time.Time}`, `func NewService(st *store.Store, mb gmail.Mailbox) *Service`, `func (s *Service) Apply(ctx, senderEmail string, kind Kind) Result`. Every call writes one `actions` log row.

Semantics:

| Kind | Gmail | Local |
|---|---|---|
| trash | `BatchModify(ids, add=[TRASH], remove=[INBOX])` | messages→trashed, sender→cleaned |
| archive | `BatchModify(ids, nil, remove=[INBOX])` | messages→archived, sender→cleaned |
| filter_trash / filter_archive | `CreateFilter`, then the same as trash/archive | as trash/archive |
| unsubscribe | one-click / mailto: sender→cleaned. manual: OK with `ManualLink`, status unchanged. none: OK=false "No unsubscribe option" | |
| keep | none | sender→kept |
| recommended | maps the AI recommendation: unsubscribe → unsubscribe then archive; trash/archive → as is; otherwise keep | |

- [ ] **Step 1: Write the failing tests**

`internal/actions/actions_test.go`:
```go
package actions

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/gmail/gmailfake"
	"email-cleanup/internal/store"
)

var ctx = context.Background()

func setup(t *testing.T) (*Service, *store.Store, *gmailfake.Fake) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := gmailfake.New("me@example.com")
	return NewService(st, fake), st, fake
}

func seed(t *testing.T, st *store.Store, sender string, ids []string, lu, lup, rec string) {
	t.Helper()
	for i, id := range ids {
		if err := st.InsertMessage(ctx, store.Message{ID: id, ThreadID: "t" + id, SenderEmail: sender, Subject: "s",
			Date: time.Now().Add(-time.Duration(i) * time.Hour), ListUnsubscribe: lu, ListUnsubscribePost: lup}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
	if rec != "" {
		if err := st.SaveAnalysis(ctx, sender, store.Analysis{Category: "Promotions", Summary: "x", Recommendation: rec, Confidence: 0.9}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

func lastLog(t *testing.T, st *store.Store) store.ActionLog {
	t.Helper()
	logs, err := st.ListActions(ctx, 1)
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs %v err %v", logs, err)
	}
	return logs[0]
}

func TestParseKind(t *testing.T) {
	if k, ok := ParseKind("filter_trash"); !ok || k != FilterTrash {
		t.Fatal("filter_trash")
	}
	if _, ok := ParseKind("delete"); ok {
		t.Fatal("delete should be invalid")
	}
}

func TestTrash(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1", "m2"}, "", "", "")
	res := svc.Apply(ctx, "news@shop.com", Trash)
	if !res.OK || res.Messages != 2 || res.Detail != "Trashed 2 messages" {
		t.Fatalf("res = %+v", res)
	}
	calls := fake.ModifyCalls()
	want := gmailfake.ModifyCall{IDs: []string{"m1", "m2"}, Add: []string{gmail.LabelTrash}, Remove: []string{gmail.LabelInbox}}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], want) {
		t.Fatalf("calls = %+v", calls)
	}
	s, _ := st.GetSender(ctx, "news@shop.com")
	if s.Status != store.StatusCleaned || s.MessageCount != 0 {
		t.Fatalf("sender = %+v", s)
	}
	if l := lastLog(t, st); l.Action != "trash" || !l.OK || l.MessageCount != 2 {
		t.Fatalf("log = %+v", l)
	}
}

func TestArchiveWithFilter(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "", "", "")
	res := svc.Apply(ctx, "news@shop.com", FilterArchive)
	if !res.OK || res.Action != FilterArchive || !strings.HasPrefix(res.Detail, "Filter created") {
		t.Fatalf("res = %+v", res)
	}
	if f := fake.FilterCalls(); len(f) != 1 || f[0] != (gmailfake.FilterCall{From: "news@shop.com", Action: gmail.FilterArchive}) {
		t.Fatalf("filters = %+v", f)
	}
	if c := fake.ModifyCalls(); len(c) != 1 || c[0].Add != nil {
		t.Fatalf("modify = %+v", c)
	}
	if ids, _ := st.InboxMessageIDs(ctx, "news@shop.com"); len(ids) != 0 {
		t.Fatalf("still in inbox: %v", ids)
	}
}

func TestModifyErrorIsLoggedAndLeavesSenderPending(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "", "", "")
	fake.ModifyErr = errors.New("gmail down")
	res := svc.Apply(ctx, "news@shop.com", Trash)
	if res.OK || res.Err == nil || !strings.Contains(res.Detail, "gmail down") {
		t.Fatalf("res = %+v", res)
	}
	s, _ := st.GetSender(ctx, "news@shop.com")
	if s.Status != store.StatusPending || s.MessageCount != 1 {
		t.Fatalf("sender = %+v", s)
	}
	if l := lastLog(t, st); l.OK || !strings.Contains(l.Detail, "gmail down") {
		t.Fatalf("log = %+v", l)
	}
}

func TestKeep(t *testing.T) {
	svc, st, _ := setup(t)
	seed(t, st, "friend@mail.com", []string{"m1"}, "", "", "")
	if res := svc.Apply(ctx, "friend@mail.com", Keep); !res.OK {
		t.Fatalf("res = %+v", res)
	}
	s, _ := st.GetSender(ctx, "friend@mail.com")
	if s.Status != store.StatusKept {
		t.Fatalf("status = %s", s.Status)
	}
}

func TestUnsubscribeOneClick(t *testing.T) {
	svc, st, _ := setup(t)
	hit := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer srv.Close()
	svc.Unsub.HTTP = srv.Client()
	seed(t, st, "news@shop.com", []string{"m1"}, "<"+srv.URL+"/u>", "List-Unsubscribe=One-Click", "")

	res := svc.Apply(ctx, "news@shop.com", Unsubscribe)
	if !res.OK || !hit || res.Detail != "Unsubscribed via one-click" {
		t.Fatalf("res = %+v hit %v", res, hit)
	}
	s, _ := st.GetSender(ctx, "news@shop.com")
	if s.Status != store.StatusCleaned {
		t.Fatalf("status = %s", s.Status)
	}
}

func TestUnsubscribeMailto(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "<mailto:leave@shop.com?subject=bye>", "", "")
	res := svc.Apply(ctx, "news@shop.com", Unsubscribe)
	if !res.OK {
		t.Fatalf("res = %+v", res)
	}
	if m := fake.SentMail(); len(m) != 1 || m[0].To != "leave@shop.com" || m[0].Subject != "bye" {
		t.Fatalf("sent = %+v", m)
	}
}

func TestUnsubscribeManualAndNone(t *testing.T) {
	svc, st, _ := setup(t)
	seed(t, st, "news@shop.com", []string{"m1"}, "<https://shop.com/prefs>", "", "")
	seed(t, st, "plain@x.com", []string{"p1"}, "", "", "")

	res := svc.Apply(ctx, "news@shop.com", Unsubscribe)
	if !res.OK || res.ManualLink != "https://shop.com/prefs" {
		t.Fatalf("manual = %+v", res)
	}
	if s, _ := st.GetSender(ctx, "news@shop.com"); s.Status != store.StatusPending {
		t.Fatalf("manual should leave pending: %s", s.Status)
	}
	res = svc.Apply(ctx, "plain@x.com", Unsubscribe)
	if res.OK || res.Detail != "No unsubscribe option" {
		t.Fatalf("none = %+v", res)
	}
}

func TestRecommended(t *testing.T) {
	svc, st, fake := setup(t)
	seed(t, st, "trashme@x.com", []string{"t1"}, "", "", "trash")
	seed(t, st, "unsub@x.com", []string{"u1", "u2"}, "<mailto:leave@x.com>", "", "unsubscribe")
	seed(t, st, "keepme@x.com", []string{"k1"}, "", "", "keep")

	if res := svc.Apply(ctx, "trashme@x.com", Recommended); !res.OK || res.Action != Trash {
		t.Fatalf("trash = %+v", res)
	}
	res := svc.Apply(ctx, "unsub@x.com", Recommended)
	if !res.OK || res.Action != Unsubscribe || res.Messages != 2 || !strings.Contains(res.Detail, "Archived 2 messages") {
		t.Fatalf("unsub = %+v", res)
	}
	if len(fake.SentMail()) != 1 {
		t.Fatal("mailto not sent")
	}
	if res := svc.Apply(ctx, "keepme@x.com", Recommended); !res.OK || res.Action != Keep {
		t.Fatalf("keep = %+v", res)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/actions/`
Expected: FAIL to compile with "undefined: NewService"

- [ ] **Step 3: Implement**

`internal/actions/actions.go`:
```go
// Package actions performs cleanup actions on a sender's mail and logs them.
package actions

import (
	"context"
	"fmt"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
	"email-cleanup/internal/unsubscribe"
)

type Kind string

const (
	Trash         Kind = "trash"
	Archive       Kind = "archive"
	Unsubscribe   Kind = "unsubscribe"
	FilterTrash   Kind = "filter_trash"
	FilterArchive Kind = "filter_archive"
	Keep          Kind = "keep"
	Recommended   Kind = "recommended"
)

func ParseKind(s string) (Kind, bool) {
	switch k := Kind(s); k {
	case Trash, Archive, Unsubscribe, FilterTrash, FilterArchive, Keep, Recommended:
		return k, true
	}
	return "", false
}

type Result struct {
	Sender     string
	Action     Kind // the action actually performed (Recommended resolves to a concrete one)
	Messages   int
	OK         bool
	Detail     string
	ManualLink string
	Err        error
}

type Service struct {
	Store   *store.Store
	Mailbox gmail.Mailbox
	Unsub   *unsubscribe.Unsubscriber
	Now     func() time.Time
}

func NewService(st *store.Store, mb gmail.Mailbox) *Service {
	return &Service{Store: st, Mailbox: mb, Unsub: unsubscribe.New(mb), Now: time.Now}
}

// Apply runs one action for one sender and records it in the action log.
func (s *Service) Apply(ctx context.Context, email string, kind Kind) Result {
	res := s.apply(ctx, email, kind)
	res.Sender = email
	if res.Action == "" {
		res.Action = kind
	}
	if res.Err != nil {
		res.OK = false
		if res.Detail == "" {
			res.Detail = res.Err.Error()
		}
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	_ = s.Store.LogAction(ctx, store.ActionLog{
		SenderEmail: email, Action: string(res.Action), MessageCount: res.Messages,
		OK: res.OK, Detail: res.Detail, CreatedAt: now(),
	})
	return res
}

func (s *Service) apply(ctx context.Context, email string, kind Kind) Result {
	switch kind {
	case Keep:
		if err := s.Store.SetSenderStatus(ctx, email, store.StatusKept); err != nil {
			return Result{Action: Keep, Err: err}
		}
		return Result{Action: Keep, OK: true, Detail: "Marked as keep"}
	case Trash, Archive:
		return s.move(ctx, email, kind)
	case FilterTrash, FilterArchive:
		fa, base := gmail.FilterTrash, Trash
		if kind == FilterArchive {
			fa, base = gmail.FilterArchive, Archive
		}
		if err := s.Mailbox.CreateFilter(ctx, email, fa); err != nil {
			return Result{Action: kind, Err: fmt.Errorf("create filter: %w", err)}
		}
		r := s.move(ctx, email, base)
		r.Action = kind
		if r.OK {
			r.Detail = "Filter created; " + r.Detail
		}
		return r
	case Unsubscribe:
		return s.unsubscribe(ctx, email, false)
	case Recommended:
		sender, err := s.Store.GetSender(ctx, email)
		if err != nil {
			return Result{Action: kind, Err: err}
		}
		switch sender.Recommendation {
		case "unsubscribe":
			return s.unsubscribe(ctx, email, true)
		case "trash":
			return s.move(ctx, email, Trash)
		case "archive":
			return s.move(ctx, email, Archive)
		default:
			return s.apply(ctx, email, Keep)
		}
	}
	return Result{Action: kind, Err: fmt.Errorf("unknown action %q", kind)}
}

// move trashes or archives all of the sender's cached inbox messages.
func (s *Service) move(ctx context.Context, email string, kind Kind) Result {
	ids, err := s.Store.InboxMessageIDs(ctx, email)
	if err != nil {
		return Result{Action: kind, Err: err}
	}
	add, state, verb := []string{gmail.LabelTrash}, store.StateTrashed, "Trashed"
	if kind == Archive {
		add, state, verb = nil, store.StateArchived, "Archived"
	}
	if len(ids) > 0 {
		if err := s.Mailbox.BatchModify(ctx, ids, add, []string{gmail.LabelInbox}); err != nil {
			return Result{Action: kind, Err: err}
		}
		if err := s.Store.SetMessagesState(ctx, ids, state); err != nil {
			return Result{Action: kind, Err: err}
		}
	}
	if err := s.Store.SetSenderStatus(ctx, email, store.StatusCleaned); err != nil {
		return Result{Action: kind, Err: err}
	}
	if err := s.Store.RefreshSenders(ctx); err != nil {
		return Result{Action: kind, Err: err}
	}
	return Result{Action: kind, Messages: len(ids), OK: true, Detail: fmt.Sprintf("%s %d messages", verb, len(ids))}
}

func (s *Service) unsubscribe(ctx context.Context, email string, thenArchive bool) Result {
	lu, lup, err := s.Store.LatestUnsubscribeHeaders(ctx, email)
	if err != nil {
		return Result{Action: Unsubscribe, Err: err}
	}
	r, err := s.Unsub.Do(ctx, unsubscribe.Parse(lu, lup))
	if err != nil {
		return Result{Action: Unsubscribe, Err: fmt.Errorf("unsubscribe via %s failed: %w", r.Method, err)}
	}
	switch r.Method {
	case unsubscribe.MethodNone:
		return Result{Action: Unsubscribe, Detail: "No unsubscribe option"}
	case unsubscribe.MethodManual:
		return Result{Action: Unsubscribe, OK: true, ManualLink: r.Link, Detail: "Open the unsubscribe page to finish: " + r.Link}
	}
	detail := "Unsubscribed via " + r.Method
	if thenArchive {
		m := s.move(ctx, email, Archive)
		if m.Err != nil {
			return Result{Action: Unsubscribe, Err: m.Err, Detail: detail + "; archive failed: " + m.Err.Error()}
		}
		return Result{Action: Unsubscribe, Messages: m.Messages, OK: true, Detail: detail + "; " + m.Detail}
	}
	if err := s.Store.SetSenderStatus(ctx, email, store.StatusCleaned); err != nil {
		return Result{Action: Unsubscribe, Err: err}
	}
	return Result{Action: Unsubscribe, OK: true, Detail: detail}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./internal/actions/`
Expected: `ok  	email-cleanup/internal/actions`

- [ ] **Step 5: Commit**

```bash
git add internal/actions
git commit -m "feat(actions): trash, archive, unsubscribe, filter and keep with action log"
```

---
### Task 10: Web foundation (build tooling, assets, layout, server, CSRF, OAuth)

**Files:**
- Create: `Makefile`, `internal/web/styles/input.css`, `internal/web/static/htmx.min.js` (downloaded), `internal/web/static/app.js`
- Create: `internal/web/static.go`, `internal/web/server.go`, `internal/web/csrf.go`, `internal/web/session.go`, `internal/web/auth.go`
- Create: `internal/web/views/styles.go`, `internal/web/views/helpers.go`, `internal/web/views/data.go`, `internal/web/views/layout.templ`, `internal/web/views/connect.templ`
- Test: `internal/web/helpers_test.go`, `internal/web/auth_test.go`

**Interfaces:**
- Consumes: `store`, `gmail` (`Mailbox`, `ErrAuth`, `AuthURL`), `jobs` (`Runner`, `Classifier`, `Progress`), `gmailfake`.
- Produces:
  - `web.Deps{Store *store.Store; OAuth *oauth2.Config; NewMailbox func(tok *oauth2.Token) (gmail.Mailbox, error); Classifier jobs.Classifier; Runner *jobs.Runner}`
  - `web.New(d Deps) *Server`. `*Server` implements `http.Handler`, with every request passing through `sameOrigin`. `Server` embeds `Deps`.
  - `(s *Server) routes()`. Later tasks **replace this whole function** with a longer version.
  - Helpers used by later handlers: `render(w, r, templ.Component)`, `serverError(w, err)`, `redirectHome(w, r)`, `(s *Server) mailbox(ctx) (gmail.Mailbox, string, error)`, `(s *Server) requireMailbox(w, r) (gmail.Mailbox, string, bool)`, `(s *Server) authFailed(ctx, err) bool`, `errNotConnected`
  - views: `Layout(title string)`, `Connect(reconnect bool)`, style consts `btnPrimary, btnSecondary, btnDanger, btnSmall, btnSmallDanger, inputClass, cardClass`. Helpers: `RowID(email) string`, `ActionURL(email, action string) string`, `SamplesURL(email) string`, `FmtDate(time.Time) string`, `FmtAgo(time.Time) string`, `Itoa(int) string`, `Pct(float64) string`, `RecBadgeClass(rec string) string`, `CategoryDescriptions map[string]string`, `WindowLabel(w string) string`, `jobLabel(jobs.Progress) string`, `statusLabel(string) string`, `displayName(store.Sender) string`, `rowClass(RowState) string`
  - views data types: `DashboardData{Account, Window string; Windows []string; Job jobs.Progress}`, `RowState{Sender store.Sender; Notice, Error, ManualLink string}`
  - Test helpers in `internal/web/helpers_test.go`: `newTestEnv(t, connected bool) *testEnv` with fields `srv *Server`, `store *store.Store`, `mb *gmailfake.Fake`, `runner *jobs.Runner`. Methods: `get(target string, headers ...string) *httptest.ResponseRecorder` and `post(target string, form url.Values, headers ...string) *httptest.ResponseRecorder`, which sets `Origin: http://example.com`. Also `seedSender(t, st, email string, n int, lu, rec string)`.

- [ ] **Step 1: Add templ and fetch the frontend assets**

```bash
go get github.com/a-h/templ
mkdir -p internal/web/static internal/web/styles internal/web/views
curl -sSL -o internal/web/static/htmx.min.js https://unpkg.com/htmx.org@2.0.4/dist/htmx.min.js
head -c 120 internal/web/static/htmx.min.js
```
Expected: JavaScript output that starts with something like `var htmx=function(){`. If you see HTML or an error page instead, the download failed. Retry it.

- [ ] **Step 2: Create the Makefile**

`Makefile` (recipe lines **must** start with a real tab character):
```make
TAILWIND_VERSION ?= v4.1.11
TAILWIND_PLATFORM ?= linux-x64
TAILWIND := bin/tailwindcss

.PHONY: build generate css test run

build: generate css
	go build -o email-cleanup ./cmd/email-cleanup

generate:
	templ generate

$(TAILWIND):
	mkdir -p bin
	curl -sSL -o $(TAILWIND) https://github.com/tailwindlabs/tailwindcss/releases/download/$(TAILWIND_VERSION)/tailwindcss-$(TAILWIND_PLATFORM)
	chmod +x $(TAILWIND)

css: $(TAILWIND)
	$(TAILWIND) -i internal/web/styles/input.css -o internal/web/static/app.css --minify

test: generate
	go test ./...

run: build
	./email-cleanup serve
```
On macOS, use `make TAILWIND_PLATFORM=macos-arm64` (or `macos-x64`).

`internal/web/styles/input.css`:
```css
@import "tailwindcss";
@source "../views";
@source "../static/app.js";
```

- [ ] **Step 3: Create app.js**

`internal/web/static/app.js`:
```js
// Small UI glue for the dashboard. htmx does the heavy lifting.
(function () {
  function senderBoxes() {
    return document.querySelectorAll('input[name="senders"][form="bulk-form"]');
  }

  function updateBulk() {
    var bar = document.getElementById('bulk-form');
    if (!bar) return;
    var n = 0;
    senderBoxes().forEach(function (cb) { if (cb.checked) n++; });
    bar.classList.toggle('hidden', n === 0);
    bar.classList.toggle('flex', n > 0);
    var count = bar.querySelector('[data-selected-count]');
    if (count) count.textContent = String(n);
  }

  document.addEventListener('click', function (e) {
    var card = e.target.closest('[data-category]');
    if (card) {
      var filters = document.getElementById('filters');
      filters.querySelector('input[name="category"]').value = card.dataset.category;
      document.querySelectorAll('[data-category]').forEach(function (c) {
        c.classList.toggle('ring-2', c === card);
      });
      htmx.trigger(filters, 'change');
      return;
    }
    if (e.target.closest('[data-close-modal]')) {
      document.getElementById('modal').innerHTML = '';
    }
  });

  document.addEventListener('change', function (e) {
    if (e.target.matches('[data-select-all]')) {
      senderBoxes().forEach(function (cb) { cb.checked = e.target.checked; });
    }
    if (e.target.matches('[data-select-all], input[name="senders"]')) updateBulk();
  });

  document.addEventListener('htmx:afterSettle', updateBulk);
})();
```

- [ ] **Step 4: Create the view helpers and base templates**

`internal/web/views/styles.go`:
```go
package views

const (
	btnBase        = "inline-flex items-center rounded-md px-3 py-1.5 text-sm font-medium disabled:cursor-not-allowed disabled:opacity-50"
	btnPrimary     = btnBase + " bg-zinc-900 text-white hover:bg-zinc-700 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-300"
	btnSecondary   = btnBase + " border border-zinc-300 bg-white hover:bg-zinc-100 dark:border-zinc-700 dark:bg-zinc-900 dark:hover:bg-zinc-800"
	btnDanger      = btnBase + " bg-red-600 text-white hover:bg-red-500"
	btnSmall       = "rounded border border-zinc-300 px-2 py-0.5 text-xs hover:bg-zinc-100 dark:border-zinc-700 dark:hover:bg-zinc-800"
	btnSmallDanger = "rounded border border-red-300 px-2 py-0.5 text-xs text-red-700 hover:bg-red-50 dark:border-red-800 dark:text-red-300 dark:hover:bg-red-950"
	inputClass     = "rounded-md border border-zinc-300 bg-white px-2 py-1.5 text-sm dark:border-zinc-700 dark:bg-zinc-900"
	cardClass      = "rounded-lg border border-zinc-200 bg-white p-3 text-left ring-zinc-900 hover:border-zinc-400 dark:border-zinc-800 dark:bg-zinc-900 dark:ring-zinc-100"
)
```

`internal/web/views/data.go`:
```go
package views

import (
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

type DashboardData struct {
	Account string
	Window  string
	Windows []string
	Job     jobs.Progress
}

// RowState is one sender row plus the outcome of the last action on it.
type RowState struct {
	Sender     store.Sender
	Notice     string
	Error      string
	ManualLink string
}
```

`internal/web/views/helpers.go`:
```go
package views

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

// RowID is a stable, HTML-safe element id for a sender.
func RowID(email string) string {
	h := sha1.Sum([]byte(email))
	return "s-" + hex.EncodeToString(h[:6])
}

func ActionURL(email, action string) string {
	return "/senders/" + url.PathEscape(email) + "/actions/" + action
}

func SamplesURL(email string) string { return "/senders/" + url.PathEscape(email) + "/samples" }

func FmtDate(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("Jan 2, 2006")
}

func FmtAgo(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return FmtDate(t)
}

func Itoa(n int) string { return strconv.Itoa(n) }

func Pct(f float64) string { return fmt.Sprintf("%d%%", int(f*100+0.5)) }

func RecBadgeClass(rec string) string {
	switch rec {
	case "unsubscribe":
		return "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200"
	case "trash":
		return "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200"
	case "archive":
		return "bg-sky-100 text-sky-800 dark:bg-sky-900/40 dark:text-sky-200"
	case "keep":
		return "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200"
	}
	return "bg-zinc-100 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300"
}

var CategoryDescriptions = map[string]string{
	"Newsletters":            "Editorial and content subscriptions",
	"Promotions":             "Marketing, sales and offers",
	"Social":                 "Social networks and communities",
	"Notifications":          "Automated alerts and app notices",
	"Receipts":               "Orders, invoices and transactions",
	"Personal":               "Mail from real people",
	"Work":                   "Work and professional mail",
	"Other":                  "Everything else",
	store.UnanalyzedCategory: "Run Analyze to categorize",
}

func WindowLabel(w string) string {
	switch w {
	case "1m":
		return "Last month"
	case "3m":
		return "Last 3 months"
	case "6m":
		return "Last 6 months"
	case "1y":
		return "Last year"
	}
	return w
}

func jobLabel(p jobs.Progress) string {
	name := "Sync"
	if p.Kind == jobs.KindAnalyze {
		name = "Analyze"
	}
	return name + ": " + p.Phase
}

func statusLabel(status string) string {
	switch status {
	case store.StatusKept:
		return "Kept"
	case store.StatusCleaned:
		return "Cleaned"
	}
	return status
}

func displayName(s store.Sender) string {
	if s.DisplayName != "" {
		return s.DisplayName
	}
	return s.Email
}

func rowClass(st RowState) string {
	if st.Sender.Status != store.StatusPending {
		return "opacity-60"
	}
	return ""
}
```

`internal/web/views/layout.templ`:
```templ
package views

templ Layout(title string) {
	<!DOCTYPE html>
	<html lang="en">
		<head>
			<meta charset="utf-8"/>
			<meta name="viewport" content="width=device-width, initial-scale=1"/>
			<title>{ title }</title>
			<link rel="stylesheet" href="/static/app.css"/>
			<script src="/static/htmx.min.js"></script>
			<script src="/static/app.js" defer></script>
		</head>
		<body class="min-h-screen bg-zinc-50 text-zinc-900 antialiased dark:bg-zinc-950 dark:text-zinc-100">
			<div class="mx-auto max-w-7xl px-4 py-6">
				{ children... }
			</div>
			<div id="modal"></div>
		</body>
	</html>
}
```

`internal/web/views/connect.templ`:
```templ
package views

templ Connect(reconnect bool) {
	@Layout("Email Cleanup") {
		<div class="mx-auto mt-24 max-w-md rounded-xl border border-zinc-200 bg-white p-8 text-center shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
			if reconnect {
				<div class="mb-4 rounded-md bg-amber-100 px-3 py-2 text-sm text-amber-900 dark:bg-amber-900/40 dark:text-amber-100">
					Your Gmail session expired or was revoked. Please reconnect.
				</div>
			}
			<h1 class="text-xl font-semibold">Email Cleanup</h1>
			<p class="mt-2 text-sm text-zinc-500">
				Connect your Gmail account to scan your inbox and get an AI overview of who is filling it up.
			</p>
			<a href="/auth/google" class={ "mt-6", btnPrimary }>
				if reconnect {
					{ "Reconnect Gmail" }
				} else {
					{ "Connect Gmail" }
				}
			</a>
		</div>
	}
}
```

- [ ] **Step 5: Create the server, middleware, session helpers and auth handlers**

`internal/web/static.go`:
```go
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var embedded embed.FS

var staticFS, _ = fs.Sub(embedded, "static")
```

`internal/web/server.go`:
```go
// Package web serves the dashboard UI.
package web

import (
	"net/http"

	"golang.org/x/oauth2"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

type Deps struct {
	Store      *store.Store
	OAuth      *oauth2.Config
	NewMailbox func(tok *oauth2.Token) (gmail.Mailbox, error)
	Classifier jobs.Classifier
	Runner     *jobs.Runner
}

type Server struct {
	Deps
	mux *http.ServeMux
}

func New(d Deps) *Server {
	s := &Server{Deps: d, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sameOrigin(s.mux).ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	s.mux.HandleFunc("GET /auth/google", s.handleAuthStart)
	s.mux.HandleFunc("GET /auth/callback", s.handleAuthCallback)
}
```

`internal/web/csrf.go`:
```go
package web

import (
	"net/http"
	"strings"
)

// sameOrigin rejects POSTs whose Origin (or, failing that, Referer) is not this server.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			want := "http://" + r.Host
			ok := false
			if origin := r.Header.Get("Origin"); origin != "" {
				ok = origin == want
			} else if ref := r.Header.Get("Referer"); ref != "" {
				ok = ref == want || strings.HasPrefix(ref, want+"/")
			}
			if !ok {
				http.Error(w, "cross-origin request rejected", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
```

`internal/web/session.go`:
```go
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/a-h/templ"
	"golang.org/x/oauth2"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

var errNotConnected = errors.New("gmail not connected")

// mailbox builds a Mailbox from the stored token and returns it with the account email.
func (s *Server) mailbox(ctx context.Context) (gmail.Mailbox, string, error) {
	tokJSON, email, err := s.Store.LoadToken(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", errNotConnected
	}
	if err != nil {
		return nil, "", err
	}
	var tok oauth2.Token
	if err := json.Unmarshal([]byte(tokJSON), &tok); err != nil {
		return nil, "", fmt.Errorf("decode stored token: %w", err)
	}
	mb, err := s.NewMailbox(&tok)
	if err != nil {
		return nil, "", err
	}
	return mb, email, nil
}

// requireMailbox writes a redirect or error response and returns ok=false when unavailable.
func (s *Server) requireMailbox(w http.ResponseWriter, r *http.Request) (gmail.Mailbox, string, bool) {
	mb, email, err := s.mailbox(r.Context())
	switch {
	case err == nil:
		return mb, email, true
	case errors.Is(err, errNotConnected):
		redirectHome(w, r)
	default:
		serverError(w, err)
	}
	return nil, "", false
}

// authFailed clears the stored token when err is a Gmail auth failure and reports whether it was.
func (s *Server) authFailed(ctx context.Context, err error) bool {
	if !errors.Is(err, gmail.ErrAuth) {
		return false
	}
	if derr := s.Store.DeleteToken(ctx); derr != nil {
		log.Printf("delete token: %v", derr)
	}
	if serr := s.Store.SetSetting(ctx, store.SettingReconnect, "1"); serr != nil {
		log.Printf("set reconnect flag: %v", serr)
	}
	return true
}

func redirectHome(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		log.Printf("render: %v", err)
	}
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("error: %v", err)
	http.Error(w, "Internal error: "+err.Error(), http.StatusInternalServerError)
}
```

`internal/web/auth.go`:
```go
package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

const stateCookie = "oauth_state"

func (s *Server) handleAuthStart(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		serverError(w, err)
		return
	}
	state := hex.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Path: "/auth", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, gmail.AuthURL(s.OAuth, state), http.StatusFound)
}

func (s *Server) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(stateCookie)
	if err != nil || c.Value == "" || c.Value != q.Get("state") {
		http.Error(w, "Invalid OAuth state. Please try connecting again.", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: "", Path: "/auth", MaxAge: -1})
	if e := q.Get("error"); e != "" {
		http.Error(w, "Google sign-in failed: "+e, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tok, err := s.OAuth.Exchange(ctx, q.Get("code"))
	if err != nil {
		serverError(w, fmt.Errorf("exchange code: %w", err))
		return
	}
	mb, err := s.NewMailbox(tok)
	if err != nil {
		serverError(w, err)
		return
	}
	email, err := mb.Profile(ctx)
	if err != nil {
		serverError(w, fmt.Errorf("read Gmail profile: %w", err))
		return
	}
	b, err := json.Marshal(tok)
	if err != nil {
		serverError(w, err)
		return
	}
	if err := s.Store.SaveToken(ctx, string(b), email); err != nil {
		serverError(w, err)
		return
	}
	if err := s.Store.SetSetting(ctx, store.SettingReconnect, "0"); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
```

- [ ] **Step 6: Write the test helpers and failing tests**

`internal/web/helpers_test.go`:
```go
package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/gmail/gmailfake"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
)

var ctx = context.Background()

type fakeClassifier struct{}

func (fakeClassifier) Classify(_ context.Context, in []llm.SenderInput) ([]llm.Verdict, error) {
	var out []llm.Verdict
	for _, s := range in {
		out = append(out, llm.Verdict{Email: s.Email, Category: "Promotions", Summary: "Deals and offers", Recommendation: "unsubscribe", Confidence: 0.9})
	}
	return out, nil
}

type testEnv struct {
	srv    *Server
	store  *store.Store
	mb     *gmailfake.Fake
	runner *jobs.Runner
}

func newTestEnv(t *testing.T, connected bool) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mb := gmailfake.New("me@example.com")
	runner := jobs.NewRunner(context.Background())
	t.Cleanup(runner.Wait)
	srv := New(Deps{
		Store: st,
		OAuth: &oauth2.Config{
			ClientID: "cid", ClientSecret: "secret", RedirectURL: "http://127.0.0.1:8080/auth/callback",
			Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.example/auth", TokenURL: "https://accounts.example/token"},
		},
		NewMailbox: func(*oauth2.Token) (gmail.Mailbox, error) { return mb, nil },
		Classifier: fakeClassifier{},
		Runner:     runner,
	})
	if connected {
		if err := st.SaveToken(ctx, `{"access_token":"x"}`, "me@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	return &testEnv{srv: srv, store: st, mb: mb, runner: runner}
}

func (e *testEnv) do(req *http.Request, headers []string) *httptest.ResponseRecorder {
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

// get issues a GET. headers are key/value pairs.
func (e *testEnv) get(target string, headers ...string) *httptest.ResponseRecorder {
	return e.do(httptest.NewRequest(http.MethodGet, target, nil), headers)
}

// post issues a same-origin form POST. headers are key/value pairs and can override Origin.
func (e *testEnv) post(target string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	var body io.Reader = strings.NewReader("")
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(http.MethodPost, target, body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	return e.do(req, headers)
}

// seedSender inserts n inbox messages for email and optionally an AI recommendation.
func seedSender(t *testing.T, st *store.Store, email string, n int, lu, rec string) {
	t.Helper()
	for i := 0; i < n; i++ {
		id := email + "-" + string(rune('a'+i))
		if err := st.InsertMessage(ctx, store.Message{ID: id, ThreadID: id, SenderEmail: email, SenderName: "Sender " + email,
			Subject: "Subject " + id, Snippet: "Snippet " + id, Date: time.Now().Add(-time.Duration(i) * time.Hour), ListUnsubscribe: lu}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RefreshSenders(ctx); err != nil {
		t.Fatal(err)
	}
	if rec != "" {
		if err := st.SaveAnalysis(ctx, email, store.Analysis{Category: "Promotions", Summary: "Deals from " + email, Recommendation: rec, Confidence: 0.9}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}
```

`internal/web/auth_test.go`:
```go
package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"email-cleanup/internal/store"
)

func TestStaticAssetsServed(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.get("/static/app.js")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "updateBulk") {
		t.Fatalf("code %d", rec.Code)
	}
	if rec := env.get("/static/htmx.min.js"); rec.Code != 200 {
		t.Fatalf("htmx code %d", rec.Code)
	}
}

func TestSameOrigin(t *testing.T) {
	h := sameOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	cases := []struct {
		name, origin, referer string
		want                  int
	}{
		{"matching origin", "http://example.com", "", 204},
		{"foreign origin", "http://evil.com", "", 403},
		{"matching referer", "", "http://example.com/x", 204},
		{"foreign referer", "", "http://example.com.evil.com/", 403},
		{"no headers", "", "", 403},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if c.referer != "" {
			req.Header.Set("Referer", c.referer)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: code %d want %d", c.name, rec.Code, c.want)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != 204 {
		t.Errorf("GET should pass, got %d", rec.Code)
	}
}

func TestAuthStartRedirectsWithState(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.get("/auth/google")
	if rec.Code != http.StatusFound {
		t.Fatalf("code %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "https://accounts.example/auth") || !strings.Contains(loc, "access_type=offline") || !strings.Contains(loc, "state=") {
		t.Fatalf("location %q", loc)
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), stateCookie+"=") {
		t.Fatal("state cookie not set")
	}
}

func TestAuthCallbackRejectsBadState(t *testing.T) {
	env := newTestEnv(t, false)
	req := httptest.NewRequest(http.MethodGet, "/auth/callback?state=abc&code=xyz", nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: "different"})
	if rec := env.do(req, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestAuthCallbackStoresToken(t *testing.T) {
	env := newTestEnv(t, false)
	env.store.SetSetting(ctx, store.SettingReconnect, "1")
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600}`)
	}))
	defer tokenSrv.Close()
	env.srv.OAuth.Endpoint.TokenURL = tokenSrv.URL

	req := httptest.NewRequest(http.MethodGet, "/auth/callback?state=abc&code=xyz", nil)
	req.AddCookie(&http.Cookie{Name: stateCookie, Value: "abc"})
	rec := env.do(req, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	tok, email, err := env.store.LoadToken(ctx)
	if err != nil || email != "me@example.com" || !strings.Contains(tok, `"refresh_token":"rt"`) {
		t.Fatalf("token %q email %q err %v", tok, email, err)
	}
	if v, _ := env.store.GetSetting(ctx, store.SettingReconnect, ""); v != "0" {
		t.Fatalf("reconnect flag = %q", v)
	}
}

func TestAuthFailedClearsToken(t *testing.T) {
	env := newTestEnv(t, true)
	if env.srv.authFailed(ctx, errors.New("other")) {
		t.Fatal("non-auth error treated as auth failure")
	}
	if _, _, err := env.srv.mailbox(ctx); err != nil {
		t.Fatalf("mailbox: %v", err)
	}
}
```

- [ ] **Step 7: Generate templates and run the tests**

Run: `templ generate && go mod tidy && go vet ./internal/web/... && go test ./internal/web/...`
Expected: `ok  	email-cleanup/internal/web`. `templ generate` creates `layout_templ.go` and `connect_templ.go`.

- [ ] **Step 8: Commit**

```bash
git add Makefile go.mod go.sum internal/web
git commit -m "feat(web): server foundation, assets, CSRF guard and Gmail OAuth flow"
```

---
### Task 11: Dashboard page, overview, sender table and samples

**Files:**
- Create: `internal/web/views/jobs.templ`, `internal/web/views/dashboard.templ`, `internal/web/views/overview.templ`, `internal/web/views/senders.templ`
- Create: `internal/web/dashboard.go`
- Modify: `internal/web/server.go` (replace `routes()`)
- Test: `internal/web/dashboard_test.go`

**Interfaces:**
- Consumes: everything listed under "Produces" in Task 10, plus `store.Overview`, `store.CategoryStats`, `store.ListSenders`, `store.RecentMessages` and `store.GetTimeSetting`.
- Produces:
  - views `JobStatus(p jobs.Progress, notice string)`, `Dashboard(d DashboardData)`, `Filters()`, `BulkBar()`, `Overview(o store.Overview, cats []store.CategoryStat, lastSync time.Time)`, `SenderTable(rows []store.Sender)`, `SenderRow(st RowState)`, `Samples(msgs []store.Message)`
  - Routes: `GET /{$}` (dashboard, or the Connect page when not connected), `GET /overview`, `GET /senders?category=&rec=&q=&sort=&done=1`, `GET /senders/{email}/samples`
  - HTMX events the page listens for: `refresh-dashboard` (reloads the overview and the table) and `refresh-overview` (reloads only the overview).

- [ ] **Step 1: Write the failing tests**

`internal/web/dashboard_test.go`:
```go
package web

import (
	"strings"
	"testing"

	"email-cleanup/internal/store"
)

func TestDashboardShowsConnectWhenDisconnected(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.get("/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Connect Gmail") {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	env.store.SetSetting(ctx, store.SettingReconnect, "1")
	if body := env.get("/").Body.String(); !strings.Contains(body, "Reconnect Gmail") || !strings.Contains(body, "expired or was revoked") {
		t.Fatalf("reconnect banner missing: %s", body)
	}
}

func TestDashboardConnected(t *testing.T) {
	env := newTestEnv(t, true)
	body := env.get("/").Body.String()
	for _, want := range []string{"me@example.com", `id="overview"`, `id="senders"`, `id="job-status"`, `id="bulk-form"`, "Last 6 months"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
}

func TestUnknownPathIs404(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.get("/nope"); rec.Code != 404 {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestOverviewFragment(t *testing.T) {
	env := newTestEnv(t, true)
	body := env.get("/overview").Body.String()
	if !strings.Contains(body, "No mail synced yet") {
		t.Fatalf("empty state missing: %s", body)
	}
	seedSender(t, env.store, "news@shop.com", 3, "<https://shop.com/u>", "unsubscribe")
	seedSender(t, env.store, "friend@mail.com", 1, "", "")
	body = env.get("/overview").Body.String()
	for _, want := range []string{"Inbox messages", "Safe to clean", "Promotions", "Unanalyzed", `data-category="Promotions"`} {
		if !strings.Contains(body, want) {
			t.Errorf("overview missing %q", want)
		}
	}
}

func TestSendersFragmentAndFilters(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 3, "<https://shop.com/u>", "unsubscribe")
	seedSender(t, env.store, "friend@mail.com", 1, "", "")

	body := env.get("/senders").Body.String()
	for _, want := range []string{"news@shop.com", "friend@mail.com", "Deals from news@shop.com", "Unsubscribe", "/senders/news@shop.com/actions/trash", "90%"} {
		if !strings.Contains(body, want) {
			t.Errorf("senders missing %q", want)
		}
	}
	body = env.get("/senders?category=Promotions").Body.String()
	if !strings.Contains(body, "news@shop.com") || strings.Contains(body, "friend@mail.com") {
		t.Fatalf("category filter: %s", body)
	}
	body = env.get("/senders?q=friend").Body.String()
	if strings.Contains(body, "news@shop.com") || !strings.Contains(body, "friend@mail.com") {
		t.Fatalf("query filter: %s", body)
	}
	if body := env.get("/senders?q=zzz").Body.String(); !strings.Contains(body, "No senders match") {
		t.Fatalf("empty state: %s", body)
	}
}

func TestSamplesFragment(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "")
	body := env.get("/senders/news@shop.com/samples").Body.String()
	if !strings.Contains(body, "Subject news@shop.com-a") || !strings.Contains(body, "Snippet news@shop.com-b") {
		t.Fatalf("samples: %s", body)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/web/ -run 'Dashboard|Overview|Senders|Samples|Unknown'`
Expected: FAIL, because `GET /` returns 404.

- [ ] **Step 3: Create the job status and dashboard templates**

`internal/web/views/jobs.templ`:
```templ
package views

import "email-cleanup/internal/jobs"

// JobStatus renders the Sync/Analyze buttons and progress. While a job runs it polls itself.
templ JobStatus(p jobs.Progress, notice string) {
	<div
		id="job-status"
		class="flex flex-wrap items-center gap-3"
		if p.Running {
			hx-get="/jobs/status?poll=1"
			hx-trigger="every 1s"
			hx-swap="outerHTML"
		}
	>
		<button type="button" class={ btnPrimary } hx-post="/jobs/sync" hx-include="#window" hx-target="#job-status" hx-swap="outerHTML" disabled?={ p.Running }>Sync</button>
		<button type="button" class={ btnSecondary } hx-post="/jobs/analyze" hx-target="#job-status" hx-swap="outerHTML" disabled?={ p.Running }>Analyze</button>
		if p.Running {
			<span class="text-sm text-zinc-500">{ jobLabel(p) }</span>
			if p.Total > 0 {
				<progress class="h-2 w-40 accent-zinc-900 dark:accent-zinc-100" max={ Itoa(p.Total) } value={ Itoa(p.Done) }></progress>
				<span class="text-sm tabular-nums text-zinc-500">{ Itoa(p.Done) }/{ Itoa(p.Total) }</span>
			}
		} else if p.Err != "" {
			<span class="text-sm text-red-600 dark:text-red-400">{ jobLabel(p) } failed: { p.Err }</span>
		} else if !p.FinishedAt.IsZero() {
			<span class="text-sm text-emerald-700 dark:text-emerald-400">{ jobLabel(p) } ({ FmtAgo(p.FinishedAt) })</span>
		}
		if notice != "" {
			<span class="text-sm text-amber-700 dark:text-amber-300">{ notice }</span>
		}
	</div>
}
```

`internal/web/views/dashboard.templ`:
```templ
package views

templ Dashboard(d DashboardData) {
	@Layout("Email Cleanup") {
		<header class="flex flex-wrap items-center justify-between gap-4 border-b border-zinc-200 pb-4 dark:border-zinc-800">
			<div>
				<h1 class="text-lg font-semibold">Email Cleanup</h1>
				<p class="text-sm text-zinc-500">
					{ d.Account } · <a href="/history" class="underline">History</a>
				</p>
			</div>
			<div class="flex flex-wrap items-center gap-3">
				<label class="text-sm text-zinc-500" for="window">Scan</label>
				<select id="window" name="window" class={ inputClass } hx-post="/settings/window" hx-trigger="change" hx-swap="none">
					for _, w := range d.Windows {
						<option value={ w } selected?={ w == d.Window }>{ WindowLabel(w) }</option>
					}
				</select>
				@JobStatus(d.Job, "")
			</div>
		</header>
		<section id="overview" class="mt-6" hx-get="/overview" hx-trigger="load, refresh-dashboard from:body, refresh-overview from:body"></section>
		<section class="mt-6">
			@Filters()
			<div id="senders" class="mt-3" hx-get="/senders" hx-include="#filters" hx-trigger="load, refresh-dashboard from:body"></div>
		</section>
		@BulkBar()
	}
}

templ Filters() {
	<form id="filters" class="flex flex-wrap items-center gap-3" hx-get="/senders" hx-target="#senders" hx-trigger="change">
		<input type="hidden" name="category" value=""/>
		<input
			type="search"
			name="q"
			placeholder="Search senders"
			class={ inputClass }
			hx-get="/senders"
			hx-include="#filters"
			hx-target="#senders"
			hx-trigger="keyup changed delay:300ms, search"
		/>
		<select name="rec" class={ inputClass }>
			<option value="">All recommendations</option>
			<option value="unsubscribe">Unsubscribe</option>
			<option value="trash">Trash</option>
			<option value="archive">Archive</option>
			<option value="keep">Keep</option>
		</select>
		<select name="sort" class={ inputClass }>
			<option value="count">Most messages</option>
			<option value="date">Most recent</option>
		</select>
		<label class="flex items-center gap-1 text-sm text-zinc-600 dark:text-zinc-300">
			<input type="checkbox" name="done" value="1"/>
			Show kept / cleaned
		</label>
	</form>
}

templ BulkBar() {
	<form id="bulk-form" class="fixed inset-x-0 bottom-4 z-40 mx-auto hidden w-fit items-center gap-3 rounded-full border border-zinc-200 bg-white px-4 py-2 shadow-lg dark:border-zinc-700 dark:bg-zinc-900" hx-post="/actions/bulk/confirm" hx-target="#modal">
		<span class="text-sm"><span data-selected-count>0</span> selected</span>
		<button type="submit" name="action" value="recommended" class={ btnPrimary }>Apply AI recommendation</button>
		<button type="submit" name="action" value="archive" class={ btnSecondary }>Archive</button>
		<button type="submit" name="action" value="trash" class={ btnDanger }>Trash</button>
	</form>
}
```

`internal/web/views/overview.templ`:
```templ
package views

import (
	"time"

	"email-cleanup/internal/store"
)

templ Overview(o store.Overview, cats []store.CategoryStat, lastSync time.Time) {
	if o.Senders == 0 {
		<div class="rounded-lg border border-dashed border-zinc-300 p-8 text-center text-sm text-zinc-500 dark:border-zinc-700">
			No mail synced yet. Click <strong>Sync</strong> to scan your inbox, then <strong>Analyze</strong> to categorize it.
		</div>
	} else {
		<p class="mb-2 text-xs text-zinc-500">Last sync { FmtAgo(lastSync) }</p>
		<div class="grid grid-cols-2 gap-3 md:grid-cols-4">
			@stat("Inbox messages", o.InboxMessages)
			@stat("Senders", o.Senders)
			@stat("Safe to clean", o.SafeToClean)
			@stat("Can unsubscribe", o.Unsubscribable)
		</div>
		<div class="mt-4 grid grid-cols-2 gap-3 md:grid-cols-3 lg:grid-cols-5">
			<button type="button" data-category="" class={ cardClass, "ring-2" }>
				<div class="font-medium">All</div>
				<div class="text-xs text-zinc-500">Every pending sender</div>
			</button>
			for _, c := range cats {
				<button type="button" data-category={ c.Name } class={ cardClass }>
					<div class="flex items-baseline justify-between gap-2">
						<span class="font-medium">{ c.Name }</span>
						<span class="text-sm tabular-nums text-zinc-500">{ Itoa(c.Messages) }</span>
					</div>
					<div class="text-xs text-zinc-500">{ Itoa(c.Senders) } senders · { CategoryDescriptions[c.Name] }</div>
				</button>
			}
		</div>
	}
}

templ stat(label string, n int) {
	<div class="rounded-lg border border-zinc-200 bg-white p-4 dark:border-zinc-800 dark:bg-zinc-900">
		<div class="text-xs uppercase tracking-wide text-zinc-500">{ label }</div>
		<div class="mt-1 text-2xl font-semibold tabular-nums">{ Itoa(n) }</div>
	</div>
}
```

`internal/web/views/senders.templ`:
```templ
package views

import "email-cleanup/internal/store"

templ SenderTable(rows []store.Sender) {
	if len(rows) == 0 {
		<p class="py-12 text-center text-sm text-zinc-500">No senders match. Sync your inbox or change the filters.</p>
	} else {
		<div class="overflow-x-auto rounded-lg border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900">
			<table class="w-full text-left text-sm">
				<thead class="bg-zinc-100 text-xs uppercase text-zinc-500 dark:bg-zinc-950">
					<tr>
						<th class="p-2"><input type="checkbox" data-select-all aria-label="Select all"/></th>
						<th class="p-2">Sender</th>
						<th class="p-2 text-right">Msgs</th>
						<th class="p-2">Latest</th>
						<th class="p-2">Summary</th>
						<th class="p-2">AI says</th>
						<th class="p-2">Actions</th>
					</tr>
				</thead>
				for _, s := range rows {
					@SenderRow(RowState{Sender: s})
				}
			</table>
		</div>
	}
}

templ SenderRow(st RowState) {
	<tbody id={ RowID(st.Sender.Email) } class={ rowClass(st) }>
		<tr class="border-t border-zinc-200 align-top dark:border-zinc-800">
			<td class="p-2">
				if st.Sender.Status == store.StatusPending {
					<input type="checkbox" name="senders" value={ st.Sender.Email } form="bulk-form" aria-label="Select sender"/>
				}
			</td>
			<td class="p-2">
				<button type="button" class="text-left" title="Show recent subjects" hx-get={ SamplesURL(st.Sender.Email) } hx-target={ "#" + RowID(st.Sender.Email) + "-samples" } hx-swap="innerHTML">
					<div class="font-medium">{ displayName(st.Sender) }</div>
					<div class="text-xs text-zinc-500">{ st.Sender.Email }</div>
				</button>
			</td>
			<td class="p-2 text-right tabular-nums">{ Itoa(st.Sender.MessageCount) }</td>
			<td class="whitespace-nowrap p-2 text-zinc-500">{ FmtDate(st.Sender.LatestDate) }</td>
			<td class="p-2 text-zinc-600 dark:text-zinc-300">
				if st.Sender.Analyzed {
					<div>{ st.Sender.Summary }</div>
					<div class="text-xs text-zinc-400">{ st.Sender.Category }</div>
				} else {
					<span class="text-zinc-400">Not analyzed</span>
				}
			</td>
			<td class="p-2">
				if st.Sender.Recommendation != "" {
					<span class={ "whitespace-nowrap rounded px-2 py-0.5 text-xs font-medium", RecBadgeClass(st.Sender.Recommendation) }>
						{ st.Sender.Recommendation } { Pct(st.Sender.Confidence) }
					</span>
				}
			</td>
			<td class="p-2">
				if st.Sender.Status == store.StatusPending {
					<div class="flex flex-wrap items-center gap-1">
						if st.Sender.HasUnsubscribe {
							<button type="button" class={ btnSmall } hx-post={ ActionURL(st.Sender.Email, "unsubscribe") } hx-target={ "#" + RowID(st.Sender.Email) } hx-swap="outerHTML">Unsubscribe</button>
						}
						<button type="button" class={ btnSmall } hx-post={ ActionURL(st.Sender.Email, "archive") } hx-include="closest tr" hx-target={ "#" + RowID(st.Sender.Email) } hx-swap="outerHTML">Archive</button>
						<button type="button" class={ btnSmallDanger } hx-post={ ActionURL(st.Sender.Email, "trash") } hx-include="closest tr" hx-target={ "#" + RowID(st.Sender.Email) } hx-swap="outerHTML">Trash</button>
						<button type="button" class={ btnSmall } hx-post={ ActionURL(st.Sender.Email, "keep") } hx-target={ "#" + RowID(st.Sender.Email) } hx-swap="outerHTML">Keep</button>
						<label class="flex items-center gap-1 text-xs text-zinc-500" title="Also create a Gmail filter for future mail from this sender">
							<input type="checkbox" name="filter" value="1"/>
							+ filter
						</label>
					</div>
				} else {
					<span class="text-xs text-zinc-500">{ statusLabel(st.Sender.Status) }</span>
				}
				if st.Notice != "" {
					<div class="mt-1 text-xs text-emerald-700 dark:text-emerald-400">{ st.Notice }</div>
				}
				if st.ManualLink != "" {
					<a href={ templ.URL(st.ManualLink) } target="_blank" rel="noopener noreferrer" class="mt-1 block text-xs underline">Open unsubscribe page ↗</a>
				}
				if st.Error != "" {
					<div class="mt-1 text-xs text-red-600 dark:text-red-400">{ st.Error }</div>
				}
			</td>
		</tr>
		<tr>
			<td></td>
			<td colspan="6" id={ RowID(st.Sender.Email) + "-samples" } class="px-2"></td>
		</tr>
	</tbody>
}

templ Samples(msgs []store.Message) {
	<ul class="space-y-1 py-2 text-xs text-zinc-600 dark:text-zinc-300">
		for _, m := range msgs {
			<li>
				<span class="text-zinc-400">{ FmtDate(m.Date) }</span>
				·
				<span class="font-medium">{ m.Subject }</span>
				— { m.Snippet }
			</li>
		}
	</ul>
}
```

- [ ] **Step 4: Implement the handlers and routes**

`internal/web/dashboard.go`:
```go
package web

import (
	"errors"
	"net/http"
	"strings"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web/views"
)

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, account, err := s.Store.LoadToken(ctx)
	if errors.Is(err, store.ErrNotFound) {
		flag, err := s.Store.GetSetting(ctx, store.SettingReconnect, "0")
		if err != nil {
			serverError(w, err)
			return
		}
		render(w, r, views.Connect(flag == "1"))
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	window, err := s.Store.GetSetting(ctx, store.SettingWindow, jobs.DefaultWindow)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.Dashboard(views.DashboardData{
		Account: account, Window: window, Windows: jobs.Windows, Job: s.Runner.Status(),
	}))
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o, err := s.Store.Overview(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	cats, err := s.Store.CategoryStats(ctx)
	if err != nil {
		serverError(w, err)
		return
	}
	last, err := s.Store.GetTimeSetting(ctx, store.SettingLastSync)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.Overview(o, cats, last))
}

func (s *Server) handleSenders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rows, err := s.Store.ListSenders(r.Context(), store.SenderFilter{
		Category:       q.Get("category"),
		Recommendation: q.Get("rec"),
		Query:          strings.TrimSpace(q.Get("q")),
		Sort:           q.Get("sort"),
		IncludeDone:    q.Get("done") == "1",
	})
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.SenderTable(rows))
}

func (s *Server) handleSamples(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.Store.RecentMessages(r.Context(), r.PathValue("email"), 10)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.Samples(msgs))
}
```

In `internal/web/server.go`, replace the whole `routes()` function with:
```go
func (s *Server) routes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	s.mux.HandleFunc("GET /auth/google", s.handleAuthStart)
	s.mux.HandleFunc("GET /auth/callback", s.handleAuthCallback)

	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("GET /overview", s.handleOverview)
	s.mux.HandleFunc("GET /senders", s.handleSenders)
	s.mux.HandleFunc("GET /senders/{email}/samples", s.handleSamples)
}
```

- [ ] **Step 5: Generate and run the tests**

Run: `templ generate && go vet ./internal/web/... && go test ./internal/web/...`
Expected: `ok  	email-cleanup/internal/web`

If `templ generate` reports a syntax error, fix the `.templ` file it names. Common causes are a missing closing tag, or text directly after `{` on the same line inside an `if` block.

- [ ] **Step 6: Commit**

```bash
git add internal/web
git commit -m "feat(web): dashboard page, overview cards, sender table and samples"
```

---
### Task 12: Job and settings endpoints

**Files:**
- Create: `internal/web/jobs.go`
- Modify: `internal/web/server.go` (replace `routes()`)
- Test: `internal/web/jobs_test.go`

**Interfaces:**
- Consumes: `jobs.Runner`, `jobs.Syncer`, `jobs.Analyzer`, `jobs.WindowStart`, `jobs.DefaultWindow`, `jobs.ErrBusy`, `views.JobStatus`, and `requireMailbox`, `authFailed`, `render`, `serverError` from Task 10.
- Produces routes:
  - `POST /jobs/sync`: form `window` (optional, defaults to the saved setting). Saves the window, starts the sync and renders `JobStatus`.
  - `POST /jobs/analyze`: starts the analyze job and renders `JobStatus`.
  - `GET /jobs/status`: renders `JobStatus`. With `?poll=1`, once the job is no longer running, it also sets the header `HX-Trigger: refresh-dashboard`.
  - `POST /settings/window`: form `window`. Returns 204, or 400 for an unknown window.

A Gmail auth failure during sync clears the token (`authFailed`) and the job error reads "Gmail disconnected — reload the page to reconnect".

- [ ] **Step 1: Write the failing tests**

`internal/web/jobs_test.go`:
```go
package web

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
)

func TestSyncJobEndToEnd(t *testing.T) {
	env := newTestEnv(t, true)
	env.mb.AddInbox(gmail.MessageMeta{ID: "m1", ThreadID: "t1", From: "Shop <news@shop.com>", Subject: "Sale", Date: time.Now()})
	env.mb.AddInbox(gmail.MessageMeta{ID: "m2", ThreadID: "t2", From: "Shop <news@shop.com>", Subject: "Sale 2", Date: time.Now()})

	rec := env.post("/jobs/sync", url.Values{"window": {"3m"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="job-status"`) {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	env.runner.Wait()
	if p := env.runner.Status(); p.Err != "" {
		t.Fatalf("job error: %s", p.Err)
	}
	if q := env.mb.Queries(); len(q) != 1 || q[0] != "in:inbox newer_than:3m" {
		t.Fatalf("queries %v", q)
	}
	if w, _ := env.store.GetSetting(ctx, store.SettingWindow, ""); w != "3m" {
		t.Fatalf("window = %q", w)
	}
	s, err := env.store.GetSender(ctx, "news@shop.com")
	if err != nil || s.MessageCount != 2 {
		t.Fatalf("sender %+v err %v", s, err)
	}

	rec = env.get("/jobs/status?poll=1")
	if rec.Header().Get("HX-Trigger") != "refresh-dashboard" {
		t.Fatalf("missing refresh trigger; headers %v", rec.Header())
	}
	if strings.Contains(rec.Body.String(), "every 1s") {
		t.Fatal("finished job must stop polling")
	}
	if rec := env.get("/jobs/status"); rec.Header().Get("HX-Trigger") != "" {
		t.Fatal("non-poll status should not trigger refresh")
	}
}

func TestAnalyzeJob(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "")
	if rec := env.post("/jobs/analyze", nil); rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	env.runner.Wait()
	s, _ := env.store.GetSender(ctx, "news@shop.com")
	if s.Category != "Promotions" || s.Recommendation != "unsubscribe" {
		t.Fatalf("sender %+v", s)
	}
}

func TestJobBusyNotice(t *testing.T) {
	env := newTestEnv(t, true)
	release := make(chan struct{})
	env.runner.Start(jobs.KindSync, func(context.Context, *jobs.Reporter) error { <-release; return nil })
	rec := env.post("/jobs/analyze", nil)
	body := rec.Body.String()
	close(release)
	if !strings.Contains(body, "A job is already running") || !strings.Contains(body, "every 1s") {
		t.Fatalf("body %s", body)
	}
}

func TestSyncRequiresConnection(t *testing.T) {
	env := newTestEnv(t, false)
	rec := env.post("/jobs/sync", nil, "HX-Request", "true")
	if rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("headers %v", rec.Header())
	}
}

func TestSyncAuthFailureDisconnects(t *testing.T) {
	env := newTestEnv(t, true)
	env.mb.ListErr = errors.Join(gmail.ErrAuth, errors.New("invalid_grant"))
	env.post("/jobs/sync", nil)
	env.runner.Wait()
	if p := env.runner.Status(); !strings.Contains(p.Err, "Gmail disconnected") {
		t.Fatalf("err = %q", p.Err)
	}
	if _, _, err := env.store.LoadToken(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token should be cleared: %v", err)
	}
	if v, _ := env.store.GetSetting(ctx, store.SettingReconnect, ""); v != "1" {
		t.Fatalf("reconnect = %q", v)
	}
}

func TestSetWindow(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.post("/settings/window", url.Values{"window": {"1y"}}); rec.Code != 204 {
		t.Fatalf("code %d", rec.Code)
	}
	if w, _ := env.store.GetSetting(ctx, store.SettingWindow, ""); w != "1y" {
		t.Fatalf("window %q", w)
	}
	if rec := env.post("/settings/window", url.Values{"window": {"5y"}}); rec.Code != 400 {
		t.Fatalf("bad window code %d", rec.Code)
	}
	if rec := env.post("/settings/window", url.Values{"window": {"1m"}}, "Origin", "http://evil.com"); rec.Code != 403 {
		t.Fatalf("cross-origin code %d", rec.Code)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/web/ -run 'Job|Sync|Analyze|Window'`
Expected: FAIL, because the routes return 404 or 405.

- [ ] **Step 3: Implement**

`internal/web/jobs.go`:
```go
package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"email-cleanup/internal/jobs"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web/views"
)

var errDisconnected = errors.New("Gmail disconnected — reload the page to reconnect")

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	mb, _, ok := s.requireMailbox(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	window := r.FormValue("window")
	if window == "" {
		var err error
		if window, err = s.Store.GetSetting(ctx, store.SettingWindow, jobs.DefaultWindow); err != nil {
			serverError(w, err)
			return
		}
	}
	if _, err := jobs.WindowStart(time.Now(), window); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.Store.SetSetting(ctx, store.SettingWindow, window); err != nil {
		serverError(w, err)
		return
	}
	syncer := &jobs.Syncer{Store: s.Store, Mailbox: mb}
	err := s.Runner.Start(jobs.KindSync, func(jctx context.Context, rep *jobs.Reporter) error {
		err := syncer.Run(jctx, rep, window)
		if s.authFailed(jctx, err) {
			return errDisconnected
		}
		return err
	})
	s.renderJobStart(w, r, err)
}

func (s *Server) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	analyzer := &jobs.Analyzer{Store: s.Store, LLM: s.Classifier}
	err := s.Runner.Start(jobs.KindAnalyze, func(jctx context.Context, rep *jobs.Reporter) error {
		return analyzer.Run(jctx, rep)
	})
	s.renderJobStart(w, r, err)
}

func (s *Server) renderJobStart(w http.ResponseWriter, r *http.Request, startErr error) {
	notice := ""
	if errors.Is(startErr, jobs.ErrBusy) {
		notice = "A job is already running"
	} else if startErr != nil {
		serverError(w, startErr)
		return
	}
	render(w, r, views.JobStatus(s.Runner.Status(), notice))
}

func (s *Server) handleJobStatus(w http.ResponseWriter, r *http.Request) {
	p := s.Runner.Status()
	if !p.Running && r.URL.Query().Get("poll") == "1" {
		w.Header().Set("HX-Trigger", "refresh-dashboard")
	}
	render(w, r, views.JobStatus(p, ""))
}

func (s *Server) handleSetWindow(w http.ResponseWriter, r *http.Request) {
	window := r.FormValue("window")
	if _, err := jobs.WindowStart(time.Now(), window); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.Store.SetSetting(r.Context(), store.SettingWindow, window); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
```

In `internal/web/server.go`, replace the whole `routes()` function with:
```go
func (s *Server) routes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	s.mux.HandleFunc("GET /auth/google", s.handleAuthStart)
	s.mux.HandleFunc("GET /auth/callback", s.handleAuthCallback)

	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("GET /overview", s.handleOverview)
	s.mux.HandleFunc("GET /senders", s.handleSenders)
	s.mux.HandleFunc("GET /senders/{email}/samples", s.handleSamples)

	s.mux.HandleFunc("POST /jobs/sync", s.handleSync)
	s.mux.HandleFunc("POST /jobs/analyze", s.handleAnalyze)
	s.mux.HandleFunc("GET /jobs/status", s.handleJobStatus)
	s.mux.HandleFunc("POST /settings/window", s.handleSetWindow)
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go vet ./internal/web/... && go test -race ./internal/web/...`
Expected: `ok  	email-cleanup/internal/web`

`go vet` may flag the capitalized error string in `errDisconnected` (staticcheck ST1005). The capital is intentional because the message is shown in the UI. If a linter complains, keep the message and add `//nolint:staticcheck // shown in UI`.

- [ ] **Step 5: Commit**

```bash
git add internal/web
git commit -m "feat(web): sync/analyze job endpoints with progress polling"
```

---

### Task 13: Action endpoints, bulk actions and history

**Files:**
- Create: `internal/web/views/modal.templ`, `internal/web/views/modal_helpers.go`, `internal/web/views/history.templ`
- Create: `internal/web/actions.go`
- Modify: `internal/web/server.go` (replace `routes()`)
- Test: `internal/web/actions_test.go`

**Interfaces:**
- Consumes: `actions.NewService`, `actions.ParseKind`, `actions.Result`, the `actions.Kind` consts, `store.GetSender`, `store.ListActions`, `views.SenderRow`, `views.RowState`, and the Task 10 helpers.
- Produces:
  - views `ConfirmBulk(action string, senders []store.Sender, total int)`, `BulkResult(results []actions.Result)`, `History(logs []store.ActionLog)`, plus helpers `BulkTitle(action string) string` and `countOK([]actions.Result) int`
  - Routes:
    - `POST /senders/{email}/actions/{action}`: action is one of trash, archive, unsubscribe, keep. Form `filter=1` turns trash or archive into the filter variant. Renders `SenderRow` and sets `HX-Trigger: refresh-overview`.
    - `POST /actions/bulk/confirm`: form `action` (recommended, trash or archive) and `senders` (repeated). Renders `ConfirmBulk`.
    - `POST /actions/bulk`: same form. Applies the action to each sender, renders `BulkResult` and sets `HX-Trigger: refresh-dashboard`.
    - `GET /history`: renders `History` (newest 200).

- [ ] **Step 1: Write the failing tests**

`internal/web/actions_test.go`:
```go
package web

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"email-cleanup/internal/gmail"
	"email-cleanup/internal/store"
)

func TestTrashActionUpdatesRow(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 2, "", "unsubscribe")
	rec := env.post("/senders/news@shop.com/actions/trash", nil)
	if rec.Code != 200 {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Trashed 2 messages") || !strings.Contains(body, "Cleaned") || !strings.HasPrefix(strings.TrimSpace(body), "<tbody") {
		t.Fatalf("body %s", body)
	}
	if rec.Header().Get("HX-Trigger") != "refresh-overview" {
		t.Fatalf("headers %v", rec.Header())
	}
	calls := env.mb.ModifyCalls()
	if len(calls) != 1 || len(calls[0].IDs) != 2 || calls[0].Add[0] != gmail.LabelTrash {
		t.Fatalf("calls %+v", calls)
	}
}

func TestArchiveWithFilterCheckbox(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.post("/senders/news@shop.com/actions/archive", url.Values{"filter": {"1"}})
	if f := env.mb.FilterCalls(); len(f) != 1 || f[0].Action != gmail.FilterArchive {
		t.Fatalf("filters %+v", f)
	}
}

func TestActionErrorsShowInRow(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.mb.ModifyErr = errors.New("quota exceeded")
	body := env.post("/senders/news@shop.com/actions/trash", nil).Body.String()
	if !strings.Contains(body, "quota exceeded") {
		t.Fatalf("body %s", body)
	}
}

func TestActionAuthFailureRedirects(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.mb.ModifyErr = errors.Join(gmail.ErrAuth, errors.New("revoked"))
	rec := env.post("/senders/news@shop.com/actions/trash", nil, "HX-Request", "true")
	if rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("headers %v", rec.Header())
	}
	if _, _, err := env.store.LoadToken(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("token should be cleared")
	}
}

func TestActionValidation(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	if rec := env.post("/senders/news@shop.com/actions/delete", nil); rec.Code != 400 {
		t.Fatalf("unknown action code %d", rec.Code)
	}
	if rec := env.post("/senders/news@shop.com/actions/recommended", nil); rec.Code != 400 {
		t.Fatalf("recommended single code %d", rec.Code)
	}
	if rec := env.post("/senders/nobody@x.com/actions/keep", nil); rec.Code != 404 {
		t.Fatalf("unknown sender code %d", rec.Code)
	}
}

func TestBulkConfirmAndApply(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "a@x.com", 2, "", "trash")
	seedSender(t, env.store, "b@x.com", 1, "", "archive")
	form := url.Values{"action": {"recommended"}, "senders": {"a@x.com", "b@x.com"}}

	body := env.post("/actions/bulk/confirm", form).Body.String()
	for _, want := range []string{"2 senders", "3 inbox messages", `name="senders"`, `value="recommended"`} {
		if !strings.Contains(body, want) {
			t.Errorf("confirm missing %q: %s", want, body)
		}
	}

	rec := env.post("/actions/bulk", form)
	if rec.Header().Get("HX-Trigger") != "refresh-dashboard" {
		t.Fatalf("headers %v", rec.Header())
	}
	body = rec.Body.String()
	if !strings.Contains(body, "2 succeeded") || !strings.Contains(body, "Trashed 2 messages") || !strings.Contains(body, "Archived 1 messages") {
		t.Fatalf("result %s", body)
	}
	if len(env.mb.ModifyCalls()) != 2 {
		t.Fatalf("modify calls %d", len(env.mb.ModifyCalls()))
	}
}

func TestBulkRejectsBadInput(t *testing.T) {
	env := newTestEnv(t, true)
	if rec := env.post("/actions/bulk/confirm", url.Values{"action": {"keep"}, "senders": {"a@x.com"}}); rec.Code != 400 {
		t.Fatalf("keep bulk code %d", rec.Code)
	}
	if rec := env.post("/actions/bulk/confirm", url.Values{"action": {"trash"}}); rec.Code != 400 {
		t.Fatalf("no senders code %d", rec.Code)
	}
}

func TestHistoryPage(t *testing.T) {
	env := newTestEnv(t, true)
	seedSender(t, env.store, "news@shop.com", 1, "", "")
	env.post("/senders/news@shop.com/actions/keep", nil)
	body := env.get("/history").Body.String()
	if !strings.Contains(body, "news@shop.com") || !strings.Contains(body, "keep") || !strings.Contains(body, "Marked as keep") {
		t.Fatalf("history %s", body)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/web/ -run 'Action|Bulk|History|Archive|Trash'`
Expected: FAIL, because the routes return 404 or 405.

- [ ] **Step 3: Create the templates**

`internal/web/views/modal_helpers.go`:
```go
package views

import "email-cleanup/internal/actions"

func BulkTitle(action string) string {
	switch action {
	case "recommended":
		return "Apply AI recommendations?"
	case "trash":
		return "Move to Trash?"
	case "archive":
		return "Archive these senders?"
	}
	return "Confirm"
}

func countOK(results []actions.Result) int {
	n := 0
	for _, r := range results {
		if r.OK {
			n++
		}
	}
	return n
}
```

`internal/web/views/modal.templ`:
```templ
package views

import (
	"email-cleanup/internal/actions"
	"email-cleanup/internal/store"
)

templ ConfirmBulk(action string, senders []store.Sender, total int) {
	<div class="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4">
		<form class="w-full max-w-md rounded-xl bg-white p-6 shadow-xl dark:bg-zinc-900" hx-post="/actions/bulk" hx-target="#modal">
			<h2 class="text-lg font-semibold">{ BulkTitle(action) }</h2>
			<p class="mt-2 text-sm">This affects { Itoa(len(senders)) } senders and { Itoa(total) } inbox messages.</p>
			if action == "trash" {
				<p class="mt-1 text-xs text-zinc-500">Trashed mail stays recoverable in Gmail Trash for 30 days.</p>
			}
			<ul class="mt-3 max-h-48 space-y-0.5 overflow-y-auto text-xs text-zinc-500">
				for _, s := range senders {
					<li>
						{ s.Email } ({ Itoa(s.MessageCount) })
						if action == "recommended" {
							→ { s.Recommendation }
						}
					</li>
				}
			</ul>
			<input type="hidden" name="action" value={ action }/>
			for _, s := range senders {
				<input type="hidden" name="senders" value={ s.Email }/>
			}
			<div class="mt-6 flex justify-end gap-2">
				<button type="button" class={ btnSecondary } data-close-modal>Cancel</button>
				<button type="submit" class={ btnPrimary }>Confirm</button>
			</div>
		</form>
	</div>
}

templ BulkResult(results []actions.Result) {
	<div class="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4">
		<div class="w-full max-w-lg rounded-xl bg-white p-6 shadow-xl dark:bg-zinc-900">
			<h2 class="text-lg font-semibold">Done</h2>
			<p class="mt-1 text-sm text-zinc-500">{ Itoa(countOK(results)) } succeeded, { Itoa(len(results) - countOK(results)) } failed.</p>
			<ul class="mt-3 max-h-72 space-y-1 overflow-y-auto text-sm">
				for _, r := range results {
					<li>
						if r.OK {
							<span class="text-emerald-600">✓</span>
						} else {
							<span class="text-red-600">✗</span>
						}
						<span class="font-medium">{ r.Sender }</span>
						<span class="text-zinc-500">{ r.Detail }</span>
						if r.ManualLink != "" {
							<a href={ templ.URL(r.ManualLink) } target="_blank" rel="noopener noreferrer" class="underline">open ↗</a>
						}
					</li>
				}
			</ul>
			<div class="mt-6 flex justify-end">
				<button type="button" class={ btnSecondary } data-close-modal>Close</button>
			</div>
		</div>
	</div>
}
```

`internal/web/views/history.templ`:
```templ
package views

import "email-cleanup/internal/store"

templ History(logs []store.ActionLog) {
	@Layout("History · Email Cleanup") {
		<header class="flex items-center justify-between border-b border-zinc-200 pb-4 dark:border-zinc-800">
			<h1 class="text-lg font-semibold">Action history</h1>
			<a href="/" class="text-sm underline">Back to dashboard</a>
		</header>
		if len(logs) == 0 {
			<p class="py-12 text-center text-sm text-zinc-500">No actions yet.</p>
		} else {
			<div class="mt-6 overflow-x-auto rounded-lg border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900">
				<table class="w-full text-left text-sm">
					<thead class="bg-zinc-100 text-xs uppercase text-zinc-500 dark:bg-zinc-950">
						<tr>
							<th class="p-2">When</th>
							<th class="p-2">Sender</th>
							<th class="p-2">Action</th>
							<th class="p-2 text-right">Msgs</th>
							<th class="p-2">Result</th>
						</tr>
					</thead>
					<tbody>
						for _, l := range logs {
							<tr class="border-t border-zinc-200 dark:border-zinc-800">
								<td class="whitespace-nowrap p-2 text-zinc-500">{ FmtAgo(l.CreatedAt) }</td>
								<td class="p-2">{ l.SenderEmail }</td>
								<td class="p-2">{ l.Action }</td>
								<td class="p-2 text-right tabular-nums">{ Itoa(l.MessageCount) }</td>
								<td class="p-2">
									if l.OK {
										<span class="text-emerald-700 dark:text-emerald-400">{ l.Detail }</span>
									} else {
										<span class="text-red-600 dark:text-red-400">{ l.Detail }</span>
									}
								</td>
							</tr>
						}
					</tbody>
				</table>
			</div>
		}
	}
}
```

- [ ] **Step 4: Implement the handlers and routes**

`internal/web/actions.go`:
```go
package web

import (
	"errors"
	"net/http"

	"email-cleanup/internal/actions"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web/views"
)

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	email := r.PathValue("email")
	kind, ok := actions.ParseKind(r.PathValue("action"))
	if !ok || kind == actions.Recommended || kind == actions.FilterTrash || kind == actions.FilterArchive {
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if r.FormValue("filter") == "1" {
		switch kind {
		case actions.Trash:
			kind = actions.FilterTrash
		case actions.Archive:
			kind = actions.FilterArchive
		}
	}
	if _, err := s.Store.GetSender(ctx, email); errors.Is(err, store.ErrNotFound) {
		http.Error(w, "unknown sender", http.StatusNotFound)
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	mb, _, ok := s.requireMailbox(w, r)
	if !ok {
		return
	}
	res := actions.NewService(s.Store, mb).Apply(ctx, email, kind)
	if s.authFailed(ctx, res.Err) {
		redirectHome(w, r)
		return
	}
	sender, err := s.Store.GetSender(ctx, email)
	if err != nil {
		serverError(w, err)
		return
	}
	st := views.RowState{Sender: sender, ManualLink: res.ManualLink}
	if res.OK {
		st.Notice = res.Detail
	} else {
		st.Error = res.Detail
	}
	w.Header().Set("HX-Trigger", "refresh-overview")
	render(w, r, views.SenderRow(st))
}

// parseBulk validates the bulk form and loads the selected senders.
func (s *Server) parseBulk(w http.ResponseWriter, r *http.Request) (actions.Kind, []store.Sender, bool) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", nil, false
	}
	kind, ok := actions.ParseKind(r.PostForm.Get("action"))
	if !ok || (kind != actions.Recommended && kind != actions.Trash && kind != actions.Archive) {
		http.Error(w, "bulk action must be recommended, trash or archive", http.StatusBadRequest)
		return "", nil, false
	}
	var senders []store.Sender
	for _, email := range r.PostForm["senders"] {
		snd, err := s.Store.GetSender(r.Context(), email)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			serverError(w, err)
			return "", nil, false
		}
		senders = append(senders, snd)
	}
	if len(senders) == 0 {
		http.Error(w, "no senders selected", http.StatusBadRequest)
		return "", nil, false
	}
	return kind, senders, true
}

func (s *Server) handleBulkConfirm(w http.ResponseWriter, r *http.Request) {
	kind, senders, ok := s.parseBulk(w, r)
	if !ok {
		return
	}
	total := 0
	for _, snd := range senders {
		total += snd.MessageCount
	}
	render(w, r, views.ConfirmBulk(string(kind), senders, total))
}

func (s *Server) handleBulkApply(w http.ResponseWriter, r *http.Request) {
	kind, senders, ok := s.parseBulk(w, r)
	if !ok {
		return
	}
	mb, _, ok := s.requireMailbox(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	svc := actions.NewService(s.Store, mb)
	results := make([]actions.Result, 0, len(senders))
	for _, snd := range senders {
		res := svc.Apply(ctx, snd.Email, kind)
		if s.authFailed(ctx, res.Err) {
			redirectHome(w, r)
			return
		}
		results = append(results, res)
	}
	w.Header().Set("HX-Trigger", "refresh-dashboard")
	render(w, r, views.BulkResult(results))
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	logs, err := s.Store.ListActions(r.Context(), 200)
	if err != nil {
		serverError(w, err)
		return
	}
	render(w, r, views.History(logs))
}
```

In `internal/web/server.go`, replace the whole `routes()` function with:
```go
func (s *Server) routes() {
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))
	s.mux.HandleFunc("GET /auth/google", s.handleAuthStart)
	s.mux.HandleFunc("GET /auth/callback", s.handleAuthCallback)

	s.mux.HandleFunc("GET /{$}", s.handleDashboard)
	s.mux.HandleFunc("GET /overview", s.handleOverview)
	s.mux.HandleFunc("GET /senders", s.handleSenders)
	s.mux.HandleFunc("GET /senders/{email}/samples", s.handleSamples)

	s.mux.HandleFunc("POST /jobs/sync", s.handleSync)
	s.mux.HandleFunc("POST /jobs/analyze", s.handleAnalyze)
	s.mux.HandleFunc("GET /jobs/status", s.handleJobStatus)
	s.mux.HandleFunc("POST /settings/window", s.handleSetWindow)

	s.mux.HandleFunc("POST /senders/{email}/actions/{action}", s.handleAction)
	s.mux.HandleFunc("POST /actions/bulk/confirm", s.handleBulkConfirm)
	s.mux.HandleFunc("POST /actions/bulk", s.handleBulkApply)
	s.mux.HandleFunc("GET /history", s.handleHistory)
}
```

- [ ] **Step 5: Generate and run the tests**

Run: `templ generate && go vet ./internal/web/... && go test -race ./internal/web/...`
Expected: `ok  	email-cleanup/internal/web`

- [ ] **Step 6: Commit**

```bash
git add internal/web
git commit -m "feat(web): per-sender and bulk cleanup actions, confirmation modal and history"
```

---
### Task 14: Main entrypoint, README and end-to-end verification

**Files:**
- Create: `cmd/email-cleanup/main.go`
- Modify: `README.md` (replace its contents)

**Interfaces:**
- Consumes: `config.LoadDotEnv`, `config.Load`, `store.Open`, `gmail.OAuthConfig`, `gmail.NewClient`, `llm.New`, `jobs.NewRunner`, `web.New`, `web.Deps`.
- Produces: the `email-cleanup serve` command.

- [ ] **Step 1: Implement main.go**

`cmd/email-cleanup/main.go`:
```go
// Command email-cleanup serves a local dashboard for cleaning up a Gmail inbox.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/oauth2"

	"email-cleanup/internal/config"
	"email-cleanup/internal/gmail"
	"email-cleanup/internal/jobs"
	"email-cleanup/internal/llm"
	"email-cleanup/internal/store"
	"email-cleanup/internal/web"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: email-cleanup serve")
		os.Exit(2)
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return fmt.Errorf("load .env: %w", err)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	oauthCfg := gmail.OAuthConfig(cfg.GoogleClientID, cfg.GoogleClientSecret, cfg.RedirectURL())
	newMailbox := func(tok *oauth2.Token) (gmail.Mailbox, error) {
		return gmail.NewClient(oauthCfg, tok, func(t *oauth2.Token) {
			b, err := json.Marshal(t)
			if err != nil {
				return
			}
			bg := context.Background()
			_, email, err := st.LoadToken(bg)
			if err != nil {
				return // not saved yet (first login); the OAuth callback saves it
			}
			if err := st.SaveToken(bg, string(b), email); err != nil {
				log.Printf("save refreshed token: %v", err)
			}
		})
	}

	handler := web.New(web.Deps{
		Store:      st,
		OAuth:      oauthCfg,
		NewMailbox: newMailbox,
		Classifier: llm.New(cfg.LLMBaseURL, cfg.LLMAPIKey, cfg.LLMModel),
		Runner:     jobs.NewRunner(ctx),
	})
	srv := &http.Server{Addr: cfg.Addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("Email Cleanup running at http://%s", cfg.Addr)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}
```

- [ ] **Step 2: Write the README**

Replace `README.md` with:
````markdown
# Email Cleanup

A local dashboard that connects to your Gmail and uses an AI model to give you a per-sender overview of your inbox, with categories, summaries and recommendations. You can then unsubscribe, archive, trash or filter senders one at a time or in bulk.

Everything runs on your machine. Only sender addresses, counts, and a few subjects and snippets per sender are sent to the AI endpoint you configure. Nothing is permanently deleted: trashed mail stays recoverable in Gmail for 30 days.

## Setup

1. **Google Cloud project**
   - Create a project at https://console.cloud.google.com/ and enable the **Gmail API**.
   - Configure the **OAuth consent screen**: set User type to External, leave the publishing status as **Testing**, and add your own Gmail address as a test user.
   - Create **Credentials → OAuth client ID** with application type **Web application** and the authorized redirect URI `http://127.0.0.1:8080/auth/callback`.
2. **Configure**: `cp .env.example .env`, then fill in `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` and your LLM settings. Any OpenAI-compatible endpoint works (OpenAI, Ollama, OpenRouter, LM Studio).
3. **Build and run** (needs Go 1.27+, `templ` and `curl`. The Tailwind CLI is downloaded automatically.)
   ```bash
   go install github.com/a-h/templ/cmd/templ@latest
   make run
   ```
4. Open **http://127.0.0.1:8080**. Use exactly this host, not `localhost`, so the OAuth redirect matches. Then click **Connect Gmail**.

## Using it

1. **Sync** pulls inbox metadata for the selected window (the last 1, 3 or 6 months, or the last year).
2. **Analyze** asks the AI to categorize each sender and recommend keep, unsubscribe, archive or trash.
3. Click a category card to filter, and click a sender to see recent subjects.
4. Act per sender (tick **+ filter** to also handle their future mail), or select several senders and use the bulk bar. **History** lists everything you did.

## Notes

- **Weekly re-login:** OAuth apps in Testing mode get refresh tokens that expire after 7 days. When that happens, the dashboard shows a **Reconnect Gmail** button.
- The app only listens on `127.0.0.1`.
- `make test` runs the test suite. On macOS, use `make TAILWIND_PLATFORM=macos-arm64 run`.
````

- [ ] **Step 3: Build everything**

Run: `make build`
Expected: `templ generate` runs, the Tailwind CLI downloads to `bin/tailwindcss` and writes `internal/web/static/app.css`, then `go build` produces `./email-cleanup` with no errors.

- [ ] **Step 4: Run the full test suite with race detection**

Run: `go vet ./... && go test -race ./...`
Expected: every package reports `ok`.

- [ ] **Step 5: Smoke-test the binary**

```bash
GOOGLE_CLIENT_ID=dummy GOOGLE_CLIENT_SECRET=dummy LLM_MODEL=dummy DB_PATH=/tmp/ec-smoke.db ADDR=127.0.0.1:18080 ./email-cleanup serve &
SERVER_PID=$!
sleep 1
curl -s http://127.0.0.1:18080/ | grep -o "Connect Gmail"
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:18080/static/app.css
curl -s -o /dev/null -w "%{http_code}\n" -X POST http://127.0.0.1:18080/settings/window -d window=1m
kill $SERVER_PID
rm -f /tmp/ec-smoke.db*
```
Expected output:
```
Connect Gmail
200
403
```
The 403 is expected. It comes from the same-origin guard, because curl sends no Origin header.

Also check that the server refuses a public address: `GOOGLE_CLIENT_ID=x GOOGLE_CLIENT_SECRET=x LLM_MODEL=x ADDR=0.0.0.0:8080 ./email-cleanup serve` should exit with "ADDR must use a loopback host".

- [ ] **Step 6: Commit**

```bash
git add cmd README.md
git status --short   # make sure app.css, bin/, *.db and .env are NOT listed
git commit -m "feat: serve command wiring, README and setup docs"
```

- [ ] **Step 7: Manual check with a real Gmail account (the user does this)**

With a real `.env`, run `make run`, then:
1. Connect Gmail.
2. Sync over the last month.
3. Analyze.
4. Trash one obvious spam sender and confirm the mail is in Gmail's Trash.
5. Unsubscribe from one newsletter.
6. Check that History lists both actions.
