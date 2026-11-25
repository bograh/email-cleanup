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
