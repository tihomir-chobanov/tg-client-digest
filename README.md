<div align="center">

# <font color="#00ADD8">🤖 Telegram Client Digest</font>

**Multi-Tenant Telegram Folder Monitor, AI Summarizer & Role-Based CRM Digest in Go**

[![Go](https://img.shields.io/badge/Go-1.26.1-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-17-4169E1?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![gotd](https://img.shields.io/badge/gotd/td-MTProto-2CA5E0?style=for-the-badge&logo=telegram&logoColor=white)](https://github.com/gotd/td)
[![pgx](https://img.shields.io/badge/pgx-v5-336791?style=for-the-badge&logo=postgresql&logoColor=white)](https://github.com/jackc/pgx)

Built with **Go (Golang)** using MTProto (`gotd/td`), **PostgreSQL** (`pgx/v5`), an OpenAI-compatible **LLM Summarizer**, and the **Telegram Bot API** following a hexagonal / layered architecture (**Domain & Ports ➔ Orchestration Service ➔ Telegram, LLM, Notifier & Postgres Adapters**). Monitors client folders across multiple employee accounts incrementally, classifies conversation stages, and delivers personalized reports to employees plus consolidated summaries to managers.

</div>

---

## <font color="#00ADD8">🚀 Technology Stack</font>

| Category | Technology |
|---|---|
| 🧠 **Language** | Go `1.26.1` |
| ✈️ **Telegram MTProto** | `github.com/gotd/td` (per-employee userbot sessions, dialog filters, peer history, `FileSessionStorage`) |
| 🤖 **Delivery Bot** | Telegram Bot API (`notifier.TelegramBot` for personal employee digests & consolidated manager reports) |
| 🧩 **LLM Summarizer** | OpenAI-compatible HTTP client (`summarizer.OpenAICompat`) for conversation summaries & stage detection |
| 🗄️ **Database** | PostgreSQL `17` (Dockerized locally, accessed via `jackc/pgx/v5` `pgxpool`) |
| 🧱 **Architecture** | Hexagonal / Layered (`domain`, `digest`, `tgclient`, `summarizer`, `notifier`, `store`, `config`) |
| ⚙️ **Configuration** | Environment variables via `.env` (local PostgreSQL typically bound on `127.0.0.1:5435`) |
| 🔄 **Migrations** | Embedded SQL migrations managed by `migrator.go` and tracked in `schema_migrations` |

---

## <font color="#00ADD8">📂 Project Architecture & Decomposition</font>

The application separates core domain models and port interfaces from external adapters (Telegram MTProto, LLM API, Telegram Bot Notifier, and PostgreSQL) and multi-tenant orchestration logic.

```text
cmd/bot/main.go      ➔ Telegram bot /no_reply and manager-only /report ➔ internal/onboarding
cmd/reader/main.go   ➔ manual CLI runs
                         └─ config.Load() ➔ store.New() + RunMigrations() ➔ db.ListActiveEmployees()
                              └─ for each employee:
                                   digest.Service.RunFor(ctx, employeeID, viewerEmployeeID)
                                     ├─ tgclient   (folder discovery + incremental history)
                                     ├─ store      (viewer/source chat cursors + run telemetry)
                                     └─ summarizer (Russian summary + stage classification)
                                   notifier.SendReport(emp.TGChatID)
                              └─ notifier.SendManagerDigest(managers)
```

| Component | Responsibility |
|---|---|
| `cmd/reader/` | CLI runner iterating over all active employees, generating per-employee digests, and dispatching personal & manager reports |
| `cmd/bot/` | Telegram bot entrypoint for employee onboarding, `/no_reply`, manager-only `/report`, `/help`, `/invite`, and role-based reports |
| `internal/reader/` | Shared per-employee digest runner used by both the CLI and the Telegram bot |
| `cmd/login/` | Optional interactive CLI utility for authenticating and creating an MTProto session outside the bot onboarding flow |
| `internal/onboarding/` | Role-based commands, employee registration, Telegram login-code/password collection, and message formatting |
| `internal/botapi/` | Telegram Bot API long-polling and messaging client |
| `internal/httpx/` | Shared URL-error sanitization for HTTP clients that use secrets in request URLs |
| `internal/config/` | Loads `.env` / environment variables and builds the PostgreSQL connection string |
| `internal/domain/` | Core entities (`Employee`, `Role`, `FolderChat`, `Message`, `ChatState`, `Stage`, `DigestRun`, `DigestReport`) and port interfaces |
| `internal/tgclient/` | MTProto adapter (`gotd/td`) handling interactive login, resolving target folders, caching peer `access_hash` values, and reading messages chronologically |
| `internal/summarizer/` | OpenAI-compatible LLM adapter generating concise Russian summaries and classifying deal/conversation stages |
| `internal/notifier/` | Telegram Bot API adapter sending individual employee digests and aggregated manager reports |
| `internal/store/` | PostgreSQL adapter (`pgxpool`), embedded SQL migration runner (`migrator.go`), and multi-tenant repositories for `employees`, `client_chats`, and `digest_runs` |
| `internal/digest/` | Orchestration service running the incremental `fetch ➔ summarize ➔ advance last_msg_id ➔ upsert state ➔ record run` loop per employee |
| `internal/scheduler/` | Timezone-aware scheduler used for optional weekday manager reports |

<details>
<summary>📁 <strong>Project folder structure</strong></summary>

```text
tg-client-digest/
├── cmd/
│   ├── login/
│   │   └── main.go
│   ├── bot/
│   │   └── main.go
│   └── reader/
│       └── main.go
├── internal/
│   ├── botapi/
│   │   └── botapi.go
│   ├── config/
│   │   └── config.go
│   ├── digest/
│   │   └── service.go
│   ├── domain/
│   │   ├── chat.go
│   │   ├── digest.go
│   │   ├── errors.go
│   │   ├── employee.go
│   │   └── invite.go
│   ├── httpx/
│   │   └── errors.go
│   ├── notifier/
│   │   └── telegram_bot.go
│   ├── onboarding/
│   │   ├── commands.go
│   │   ├── format.go
│   │   ├── messages.go
│   │   ├── registration.go
│   │   └── service.go
│   ├── reader/
│   │   └── reader.go
│   ├── scheduler/
│   │   └── scheduler.go
│   ├── store/
│   │   ├── migrator.go
│   │   ├── onboarding.go
│   │   └── postgres.go
│   ├── summarizer/
│   │   └── openai_compat.go
│   └── tgclient/
│       ├── auth.go
│       ├── codelogin.go
│       └── client.go
├── migrations/
│   ├── 000001_init_schema.down.sql
│   ├── 000001_init_schema.up.sql
│   ├── 000002_add_employees.down.sql
│   ├── 000002_add_employees.up.sql
│   ├── 000003_add_invites.down.sql
│   ├── 000003_add_invites.up.sql
│   ├── 000004_add_digest_viewers.down.sql
│   ├── 000004_add_digest_viewers.up.sql
│   ├── 000005_add_waiting_since.down.sql
│   ├── 000005_add_waiting_since.up.sql
│   ├── 000006_include_peer_type_in_chat_keys.down.sql
│   ├── 000006_include_peer_type_in_chat_keys.up.sql
│   └── migrations.go
├── sessions/               # Git-ignored per-employee MTProto session files
├── .env.example
├── .gitignore
├── docker-compose.yml
├── go.mod
├── go.sum
└── README.md
```

</details>

---

## <font color="#00ADD8">🗄️ Database Schema & Multi-Tenant Logic</font>

PostgreSQL isolates progress and execution history per employee and report viewer across four principal tables:

<table>
<tr><td>👥</td><td><code>employees</code></td><td>Stores active staff and managers (<code>id</code>, <code>full_name</code>, <code>role</code> [<code>employee</code> | <code>manager</code>], <code>telegram_chat_id</code>, <code>folder_name</code>, <code>session_path</code>, <code>is_active</code>).</td></tr>
<tr><td>💬</td><td><code>client_chats</code></td><td>Tracks each monitored peer per source employee and viewer (<code>viewer_employee_id</code>, <code>employee_id</code>, <code>peer_type</code>, <code>peer_id</code>, <code>title</code>, <code>last_msg_id</code>, <code>stage</code>, <code>last_summary</code>, <code>last_activity_at</code>, <code>updated_at</code>). Peer type is part of the key because Telegram user, group, and channel ID spaces are distinct.</td></tr>
<tr><td>📊</td><td><code>digest_runs</code></td><td>Records summary metrics per employee run (<code>employee_id</code>, <code>folder_name</code>, <code>chats_checked</code>, <code>chats_with_new_msgs</code>, <code>status</code>, <code>error_message</code>, <code>created_at</code>).</td></tr>
<tr><td>📨</td><td><code>employee_invites</code></td><td>Stores one-time, 24-hour employee onboarding invitations (<code>token</code>, <code>full_name</code>, <code>folder_name</code>, <code>created_by</code>, <code>expires_at</code>, <code>used_at</code>, <code>created_at</code>).</td></tr>
<tr><td>🧾</td><td><code>schema_migrations</code></td><td>Tracks applied SQL migrations executed automatically on startup.</td></tr>
</table>

### How incremental multi-tenant fetching works

1. `ListActiveEmployees` loads all active accounts from `employees`.
2. For each employee, `tgclient.New` loads their isolated session file (`session_path`) and `ListFolderChats` locates their configured folder (`folder_name`), caching `access_hash` values per client instance.
3. `GetChatState` loads the existing `(viewer_employee_id, employee_id, peer_type, peer_id)` cursor (`last_msg_id`, defaulting to `0` on the first run).
4. `FetchNewMessages` queries Telegram history with `MinID: afterMsgID` (capped by `InitialMessagePool` on initial scan) and orders messages chronologically (`oldest -> newest`).
5. When new messages exist, `Summarizer` produces a brief summary and classifies the conversation stage (`new`, `waiting_client`, `waiting_us`, `in_negotiation`, `on_hold`, `closed`).
6. `UpsertChatState` advances `last_msg_id` monotonically (`GREATEST(client_chats.last_msg_id, EXCLUDED.last_msg_id)`) and persists the stage and summary.
7. `RecordDigestRun` logs the run outcome (`success`, `partial_error`, or `failed`), `SendReport` notifies the employee, and `SendManagerDigest` sends a consolidated report to all active `manager` accounts.

---

## <font color="#00ADD8">⚙️ Development Guide</font>

### ▶️ Quick Start

**1. Clone the repository**

```bash
git clone <your-private-repo-url>
cd tg-client-digest
```

**2. Start PostgreSQL**

Start the local PostgreSQL 17 instance via Docker:

```bash
docker compose up -d
```

**3. Configure Environment Variables**

Copy `.env.example` to `.env` and configure:
* Telegram API credentials (`TG_API_ID`, `TG_API_HASH`, optional fallback `TG_PHONE`, `TG_SESSION_PATH`, `TG_FOLDER_NAME`)
* Telegram Bot token (`TG_BOT_TOKEN`)
* LLM API settings (`LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL`)
* PostgreSQL connection settings (e.g., host `127.0.0.1`, port `5435`)

> ⚠️ Never commit `.env`, `session.json`, or anything inside `sessions/` to Git.

**4. Onboard a New Employee**

The employee registration workflow is automated through the Telegram bot. A manager does not need to insert an employee record or session path manually.

1. The manager sends `/invite Имя Фамилия | Clients` to the bot. The folder suffix is optional and defaults to `Clients`.
2. The bot creates a one-time, 24-hour invitation link and sends it back to the manager.
3. The employee opens the link. The bot verifies that it is still valid and asks for `/confirm` consent.
4. The employee shares their own phone number with the bot.
5. The bot starts an interactive MTProto login for that Telegram account:
   - sends the Telegram login code to the employee;
   - asks for the 5–6 digit code using `1-2-3-4-5` formatting;
   - asks for the two-step verification password only if the account requires it.
6. After successful login, the bot creates `sessions/emp_<employee_id>.json`, stores the employee as active with role `employee`, and notifies the manager.

The optional `cmd/login` utility remains available for manual session creation or recovery. It is no longer required for normal onboarding.

**5. Request a Digest from the Bot**

Start the Telegram bot after PostgreSQL and migrations are ready:

```bash
go run ./cmd/bot
```

Employees can send `/no_reply` to see only their own chats that need a reply from us in the last two days. Managers can use `/no_reply` to review active employees' chats and `/report` for the full consolidated report (with LLM summaries) across all active employees. `/report` is manager-only. `/help` lists the commands available to the current role; access is determined from the active employee role in the database.

The bot sets a per-role Telegram command menu (`setMyCommands`): a guest menu by default and a chat-scoped menu for every active employee, refreshed on startup, after registration and on `/help`.

Manager `/no_reply` and `/report` process up to three employees concurrently; concurrent digest runs for the same employee are blocked until the active run finishes.

### 🕘 Scheduled Manager Digest

The 09:00 Asia/Almaty manager digest scheduler is disabled by default. To enable it, set `SCHEDULER_ENABLED=true`; it runs Monday through Friday. Keep the bot service running for scheduled reports.

The CLI remains available for scheduled or manual runs:

```bash
go mod tidy
go run ./cmd/reader
```

Optional CLI flags:
* `-json` — print structured JSON reports to stdout
* `-notify=false` — dry-run without sending Telegram bot messages
* `-audience=all|managers|employees` — select recipients for Telegram reports

### 🧪 Build & Verification

```bash
go build ./...
go vet ./...
go test ./...
```

---

## <font color="#00ADD8">🗺️ Roadmap</font>

- [x] Domain models & port interfaces (`ChatReader`, `StateRepository`, `Summarizer`)
- [x] PostgreSQL schema migrations, `pgxpool` store, and `digest_runs` telemetry
- [x] Folder chat listing, `access_hash` caching, and incremental message retrieval
- [x] OpenAI-compatible `Summarizer` adapter with stage classification (`new`, `waiting_client`, `waiting_us`, `in_negotiation`, `on_hold`, `closed`)
- [x] Multi-tenant employee isolation (`employees` table, per-employee sessions)
- [x] Automated Telegram-bot employee onboarding (`/invite`, consent, phone, MTProto code/password login, database registration)
- [x] Telegram Bot API delivery for individual employee digests and consolidated manager reports
- [x] Separate new-message cursors for employee and manager viewers
- [x] Concurrent digest-run protection per employee
- [x] Unit tests across digest, onboarding, notifier, summarizer, reader, Telegram adapters, config, domain, store, migrations, and reader CLI
- [x] Single persistent MTProto connection per employee run (reusing `FetchFolderActivity` inside one `client.Run` session for all folder chats)
- [x] Daily manager digest scheduler at 09:00 Asia/Almaty (initially every day, including weekends)
- [ ] Switch the manager scheduler to Monday-Friday after the 2026-12-13 live test
- [ ] Background recovery/re-login workflow for expired or revoked Telegram sessions

<div align="center">

✨ **Developed by [Tihomir Chobanov](https://github.com/tihomir-chobanov)** ✨

</div>
```