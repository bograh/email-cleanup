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
- **Disconnect** (next to your email in the header) revokes the app's Google access, forgets the token and deletes the cached mail data on this computer. Your action history is kept. To switch accounts, disconnect and then connect again.
- The app only listens on `127.0.0.1`.
- `make test` runs the test suite. On macOS, use `make TAILWIND_PLATFORM=macos-arm64 run`.
