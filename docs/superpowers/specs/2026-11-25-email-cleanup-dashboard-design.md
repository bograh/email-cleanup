# Email Cleanup Dashboard — Design

Date: 2026-11-25
Status: Approved (pending spec review)

## Goal

A local, single-user web dashboard that connects to one Gmail account, uses an LLM to categorize and summarize inbox mail **per sender**, and lets the user clean up quickly: trash, archive, unsubscribe, and create filters for future mail.

## Non-goals

- Multi-user or hosted deployment (no user accounts, no Google app verification).
- Permanent deletion (only Gmail Trash, recoverable for 30 days).
- Per-email classification or reading full message bodies.
- Scanning outside the inbox (Sent, Drafts, Archive).

## Tech stack

- Go 1.27, single binary
- templ for views, HTMX (vendored) for interactivity
- Tailwind via the standalone CLI (no Node)
- SQLite via `modernc.org/sqlite` (pure Go, no CGO)
- Gmail API via `golang.org/x/oauth2` and `google.golang.org/api/gmail/v1`
- An LLM via any OpenAI-compatible Chat Completions endpoint (OpenAI, Ollama, OpenRouter, LM Studio, …)

## Configuration

Env vars, with an optional `.env` file:

| Var | Required | Default | Purpose |
|---|---|---|---|
| `GOOGLE_CLIENT_ID` | yes | — | OAuth client (Desktop/Web type, testing mode) |
| `GOOGLE_CLIENT_SECRET` | yes | — | |
| `LLM_BASE_URL` | no | `https://api.openai.com/v1` | OpenAI-compatible base URL |
| `LLM_API_KEY` | no | empty | Omitted for local servers like Ollama |
| `LLM_MODEL` | yes | — | e.g. `gpt-4o-mini`, `llama3.1` |
| `DB_PATH` | no | `./email-cleanup.db` | SQLite file |
| `ADDR` | no | `127.0.0.1:8080` | Listen address (must be loopback) |

OAuth redirect URL: `http://127.0.0.1:8080/auth/callback`, derived from `ADDR`.

## Architecture

The binary `cmd/email-cleanup` runs `serve`. The dashboard reads only from SQLite. Gmail and the LLM are called only by background jobs and by user actions.

```
browser ──HTMX──▶ web ──▶ store (SQLite)
                   │
                   ├──▶ jobs ──▶ gmail (Mailbox) ──▶ Gmail API
                   │         └─▶ llm ──▶ OpenAI-compatible API
                   └──▶ actions ──▶ gmail, unsubscribe
```

### Packages (`internal/`)

| Package | Responsibility | Depends on |
|---|---|---|
| `config` | Load and validate settings | — |
| `store` | SQLite connection, embedded SQL migrations, queries | — |
| `gmail` | OAuth flow and token persistence; implements the `Mailbox` interface: `ListInboxIDs(ctx, query)`, `GetMetadata(ctx, id)`, `BatchModify(ctx, ids, add, remove)`, `CreateFilter(ctx, from, action)`, `SendMail(ctx, to, subject, body)`, `Profile(ctx)` | oauth2, gmail/v1 |
| `llm` | Minimal OpenAI-compatible chat client (`response_format: json_object`), plus `Classify(ctx, []SenderInput) ([]Verdict, error)` | net/http |
| `unsubscribe` | Parses `List-Unsubscribe` / `List-Unsubscribe-Post`; executes one-click POST (RFC 8058) or mailto via `Mailbox.SendMail`; otherwise returns the https link for manual use | gmail.Mailbox |
| `jobs` | Runs at most one background job at a time (sync or analyze); in-memory progress `{kind, done, total, phase, err, finished}` | gmail, llm, store |
| `web` | Handlers, templ components, HTMX fragments, embedded static assets | all |

### Gmail scopes

- `https://www.googleapis.com/auth/gmail.modify`: read metadata, trash, archive
- `https://www.googleapis.com/auth/gmail.settings.basic`: create filters
- `https://www.googleapis.com/auth/gmail.send`: mailto unsubscribes

The OAuth app stays in **testing** mode with the user as the only test user. Known limitation: refresh tokens expire after 7 days, so the user must reconnect weekly. The UI detects this and shows a "Reconnect Gmail" banner.

### Build

A `Makefile` with these targets:
- `generate`: `templ generate`
- `css`: `tailwindcss -i web/styles/input.css -o web/static/app.css --minify`
- `build`: generate + css + `go build`
- `dev`: run with watch, if convenient
- `test`: `go test ./...`

Static assets (`app.css`, `htmx.min.js`) are embedded with `go:embed`.

## Data model (SQLite)

```sql
CREATE TABLE oauth_token (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  token_json TEXT NOT NULL,
  account_email TEXT NOT NULL,
  updated_at TIMESTAMP NOT NULL
);

CREATE TABLE messages (
  id TEXT PRIMARY KEY,
  thread_id TEXT NOT NULL,
  sender_email TEXT NOT NULL,          -- lowercased
  sender_name TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  snippet TEXT NOT NULL DEFAULT '',
  date TIMESTAMP NOT NULL,
  list_unsubscribe TEXT NOT NULL DEFAULT '',
  list_unsubscribe_post TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL DEFAULT 'inbox'  -- inbox | archived | trashed
);
CREATE INDEX idx_messages_sender ON messages(sender_email, state);

CREATE TABLE senders (
  email TEXT PRIMARY KEY,
  domain TEXT NOT NULL,
  display_name TEXT NOT NULL DEFAULT '',
  message_count INTEGER NOT NULL,      -- count of state='inbox'
  latest_date TIMESTAMP,
  has_unsubscribe INTEGER NOT NULL DEFAULT 0,
  category TEXT,                       -- NULL until analyzed
  summary TEXT,
  recommendation TEXT,                 -- keep | unsubscribe | trash | archive
  confidence REAL,
  analyzed_at TIMESTAMP,
  analyzed_count INTEGER,              -- message_count when last analyzed
  status TEXT NOT NULL DEFAULT 'pending' -- pending | kept | cleaned
);

CREATE TABLE actions (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  sender_email TEXT NOT NULL,
  action TEXT NOT NULL,                -- trash | archive | unsubscribe | filter_trash | filter_archive | keep
  message_count INTEGER NOT NULL DEFAULT 0,
  ok INTEGER NOT NULL,
  detail TEXT NOT NULL DEFAULT '',     -- error message, or manual unsubscribe link
  created_at TIMESTAMP NOT NULL
);

CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
-- keys: window (e.g. '6m'), last_sync_at, last_analyze_at
```

Aggregating `senders` is one upsert over `SELECT ... FROM messages WHERE state='inbox' GROUP BY sender_email`. It preserves the AI fields and `status`. Senders with zero inbox messages keep their row with `message_count = 0`, and the dashboard hides them.

## Flows

### Connect

1. `/auth/google` generates a random `state`, stores it in a short-lived cookie, and redirects to Google with `access_type=offline&prompt=consent`.
2. `/auth/callback` verifies `state`, exchanges the code, calls `Profile` to get the account email, and saves the token.
3. The token source persists refreshed tokens back to `oauth_token`.

### Sync (job)

The window comes from settings: `1m | 3m | 6m | 1y`. The default is `6m`.

1. Phase "listing": `messages.list` with `q = "in:inbox newer_than:<window>"`, paginated (500 per page), collecting all IDs.
2. Phase "fetching": for IDs not in `messages`, run `messages.get` with `format=metadata` and `metadataHeaders=From,Subject,Date,List-Unsubscribe,List-Unsubscribe-Post`. Concurrency is 10. Each message is inserted as soon as it is fetched, so a failed sync resumes.
3. Cached messages with `state='inbox'` whose ID was **not** in the listed set **and** whose date is inside the window are set to `archived`, because they left the inbox outside this app.
4. Re-aggregate `senders`. Set `last_sync_at`.

The `From` header is parsed with `net/mail.ParseAddress`, and the email is lowercased. If parsing fails, the raw value goes in `sender_email`.

### Analyze (job)

1. Select senders where `status='pending' AND message_count > 0 AND (analyzed_at IS NULL OR message_count <> analyzed_count)`.
2. Send them in batches of 25. Per sender, the input is `{email, name, count, has_unsubscribe, samples: [{subject, snippet}] x3 most recent}`. Snippets are truncated to 160 characters.
3. The system prompt defines the fixed categories and recommendation rules, and requires a JSON object `{"senders":[{"email","category","summary","recommendation","confidence"}]}`.
4. Categories: `Newsletters`, `Promotions`, `Social`, `Notifications`, `Receipts`, `Personal`, `Work`, `Other`.
5. Validation:
   - Unknown category becomes `Other`.
   - Unknown recommendation becomes `keep`.
   - Confidence is clamped to [0, 1].
   - Summary is capped at 200 characters.
   - Senders missing from the response are retried in the next batch once, then get the fallback.
6. A batch with malformed JSON is retried once. If it fails again, every sender in it gets the fallback `Other / keep / confidence 0 / "Could not analyze"`.
7. Write the results with `analyzed_at = now` and `analyzed_count = message_count`.

### Actions

Endpoint: `POST /senders/{email}/actions/{action}`. Bulk endpoint: `POST /actions/bulk` with a form listing senders plus an action, where the action can be `recommended`.

| Action | Gmail operation | Local effect |
|---|---|---|
| `trash` | `BatchModify(ids, add=[TRASH], remove=[INBOX])`, chunked at 1000 | messages→`trashed`, sender `status=cleaned` |
| `archive` | `BatchModify(ids, remove=[INBOX])` | messages→`archived`, sender `status=cleaned` |
| `unsubscribe` | See below | sender `status=cleaned` on success |
| `filter_trash` / `filter_archive` | `CreateFilter(from=email, action)`, then the same as trash/archive for current mail | as trash/archive |
| `keep` | none | sender `status=kept` |
| `recommended` (bulk only) | Maps the sender's AI recommendation: `unsubscribe` runs unsubscribe then archive; `trash` and `archive` run as is; `keep` sets status to kept | as above |

Unsubscribe uses the first option that applies:
1. If `List-Unsubscribe-Post: List-Unsubscribe=One-Click` is set and there is an `https` URI, POST `List-Unsubscribe=One-Click` to it, with a 10s timeout and success on any 2xx.
2. Otherwise, if there is a `mailto:` URI, send through `SendMail`, using the subject and body from the URI params, or "unsubscribe" by default.
3. Otherwise, if there is an `https` URI, return it as a manual link. The row shows "Open unsubscribe page ↗", and `status` stays pending until the user trashes, archives or keeps the sender.
4. Otherwise, report "No unsubscribe option".

The `List-Unsubscribe` header is taken from the sender's most recent message that has one.

Every action writes an `actions` row. Bulk actions process senders one by one and continue after failures.

## UI

### `/` (dashboard)

- **Not connected:** a centered card with "Connect Gmail". A token error shows a "Reconnect Gmail" banner.
- **Header:**
  - account email and last sync time
  - window `<select>` (`hx-post /settings/window`)
  - **Sync** and **Analyze** buttons (`hx-post /jobs/sync`, `/jobs/analyze`). Both are disabled while a job runs.
- **Progress:** while a job runs, a fragment polls `GET /jobs/status` with `hx-trigger="every 1s"`. When the job finishes, the fragment returns without the poll trigger and sends an `HX-Trigger: refresh-dashboard` header, which reloads the overview and the table.
- **Overview strip:**
  - inbox messages
  - unique senders
  - "safe to clean", the messages from senders whose recommendation is not `keep`
  - senders with unsubscribe available
- **Category cards:** name, sender count and message count. Clicking a card sets the `category` filter on the table. An "All" card is included.
- **Sender table** (`GET /senders?category=&rec=&q=&sort=count|date`), showing pending senders by default and with a "show kept/cleaned" toggle:
  - Columns: checkbox, sender name and email/domain, count, latest date, AI summary, a recommendation badge with confidence, and actions (Unsubscribe if available, Archive, Trash, Keep, and a "+ filter" checkbox that turns Archive/Trash into the filter variants).
  - Clicking a row expands its recent subjects (`GET /senders/{email}/samples`).
  - Each action swaps the row with `hx-swap="outerHTML"`, showing a done state or an inline error.
- **Bulk bar:** appears when rows are selected. It has "Apply recommendation", "Archive" and "Trash". Each opens a confirmation modal that shows the total sender and message counts.

### `/history`

The `actions` log, newest first: time, sender, action, count, ok/error, detail.

### Styling

Tailwind, with a neutral, dense layout. Dark mode via `prefers-color-scheme`.

## Error handling

- **Gmail calls:** retry 429/5xx with exponential backoff and jitter, up to 5 attempts.
- **`oauth2` invalid_grant / 401:** clear the token and show the reconnect banner. A running job stops with "Gmail disconnected".
- **Jobs:** an error stops the job and shows the message in the progress fragment. Partial progress is kept. Starting a job while one runs returns 409, and the UI shows "A job is already running".
- **LLM:** HTTP errors are retried twice with backoff, then the batch gets the fallback and the job continues. If every batch fails, the job ends with an error that names the endpoint and status.
- **Actions:** errors are logged to `actions`, shown inline on the row, and never abort a bulk run.

## Security and safety

- Listen on loopback only. Config validation rejects non-loopback `ADDR`.
- The OAuth `state` is checked through a cookie.
- No permanent deletes. The `gmail.modify` scope can't permanently delete anyway, except by emptying trash, which the app never does.
- Unsubscribe POSTs go only to `https://` URLs, with redirects capped at 3.
- Bulk actions require confirmation.
- The token is stored only in the local SQLite file. `.env` and `*.db` are in `.gitignore`.
- POST handlers check that `Origin`/`Referer` matches the server host, as a basic CSRF guard on localhost.

## Testing

- `store`: temp-file DB tests for migrations, message upsert, sender aggregation that preserves AI fields, and state transitions.
- `llm`: an `httptest` fake server that checks the request body (model, response_format, messages). Covers parsing valid, malformed, unknown-category, missing-sender and out-of-range-confidence responses.
- `unsubscribe`: table tests for header parsing (angle-bracketed lists, multiple URIs, mailto with subject/body params, the one-click flag). An `httptest` server tests the one-click POST.
- `jobs`: sync and analyze using a fake `Mailbox` and a fake LLM server. Covers resume after a partial failure and archived detection.
- `web`: `httptest` tests that handlers render the expected fragments, and that the action endpoints call the fake `Mailbox` with the right IDs and labels.
- No live Gmail tests. The README documents a manual smoke test.

## Setup documentation (README)

1. Create a Google Cloud project and enable the Gmail API.
2. Configure the OAuth consent screen as External, in Testing, and add your address as a test user.
3. Create an OAuth client ID of type Web application, with the redirect `http://127.0.0.1:8080/auth/callback`.
4. Copy `.env.example` to `.env` and fill in the values.
5. Run `make build && ./email-cleanup serve`.
