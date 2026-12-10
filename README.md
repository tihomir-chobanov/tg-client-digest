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
cmd/login/main.go  ➔ config.Load() ➔ tgclient.Login() ➔ sessions/<employee>.json

cmd/reader/main.go ➔ config.Load() ➔ store.New() + RunMigrations() ➔ db.ListActiveEmployees()
                                                                         └─ for each employee:
                                                                              digest.Service.Run(ctx, emp.ID)
                                                                                ├─ tgclient   (ListFolderChats, FetchNewMessages)
                                                                                ├─ store      (GetChatState, UpsertChatState, RecordDigestRun)
                                                                                └─ summarizer (SummarizeChat ➔ stage + summary)
                                                                              notifier.SendReport(emp.TGChatID)
                                                                         └─ notifier.SendManagerDigest(managers)
```

| Component | Responsibility |
|---|---|
| `cmd/reader/` | CLI runner iterating over all active employees, generating per-employee digests, and dispatching personal & manager reports |
| `internal/reader/` | Shared per-employee digest runner used by both the CLI and the Telegram bot |
| `cmd/login/` | Interactive CLI onboarding utility to authenticate an employee's Telegram account via MTProto and persist their session file |
| `internal/config/` | Loads `.env` / environment variables and builds the PostgreSQL connection string |
| `internal/domain/` | Core entities (`Employee`, `Role`, `FolderChat`, `Message`, `ChatState`, `Stage`, `DigestRun`, `DigestReport`) and port interfaces |
| `internal/tgclient/` | MTProto adapter (`gotd/td`) handling interactive login, resolving target folders, caching peer `access_hash` values, and reading messages chronologically |
| `internal/summarizer/` | OpenAI-compatible LLM adapter generating concise Russian summaries and classifying deal/conversation stages |
| `internal/notifier/` | Telegram Bot API adapter sending individual employee digests and aggregated manager reports |
| `internal/store/` | PostgreSQL adapter (`pgxpool`), embedded SQL migration runner (`migrator.go`), and multi-tenant repositories for `employees`, `client_chats`, and `digest_runs` |
| `internal/digest/` | Orchestration service running the incremental `fetch ➔ summarize ➔ advance last_msg_id ➔ upsert state ➔ record run` loop per employee |

<details>
<summary>📁 <strong>Project folder structure</strong></summary>

```text
tg-client-digest/
├── cmd/
│   ├── login/
│   │   └── main.go
│   └── reader/
│       └── main.go
├── internal/
│   ├── config/
│   │   └── config.go
│   ├── digest/
│   │   └── service.go
│   ├── domain/
│   │   ├── chat.go
│   │   ├── digest.go
│   │   └── employee.go
│   ├── notifier/
│   │   └── telegram_bot.go
│   ├── store/
│   │   ├── migrator.go
│   │   └── postgres.go
│   ├── summarizer/
│   │   └── openai_compat.go
│   └── tgclient/
│       ├── auth.go
│       └── client.go
├── migrations/
│   ├── 000001_init_schema.down.sql
│   ├── 000001_init_schema.up.sql
│   ├── 000002_add_employees.down.sql
│   ├── 000002_add_employees.up.sql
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

PostgreSQL isolates progress and execution history per `employee_id` across four tables:

<table>
<tr><td>👥</td><td><code>employees</code></td><td>Stores active staff and managers (<code>id</code>, <code>full_name</code>, <code>role</code> [<code>employee</code> | <code>manager</code>], <code>telegram_chat_id</code>, <code>folder_name</code>, <code>session_path</code>, <code>is_active</code>).</td></tr>
<tr><td>💬</td><td><code>client_chats</code></td><td>Tracks each monitored peer per employee (<code>employee_id</code>, <code>peer_id</code>, <code>peer_type</code>, <code>title</code>, <code>last_msg_id</code>, <code>stage</code>, <code>last_summary</code>, <code>last_activity_at</code>, <code>updated_at</code>).</td></tr>
<tr><td>📊</td><td><code>digest_runs</code></td><td>Records summary metrics per employee run (<code>employee_id</code>, <code>folder_name</code>, <code>chats_checked</code>, <code>chats_with_new_msgs</code>, <code>status</code>, <code>error_message</code>, <code>created_at</code>).</td></tr>
<tr><td>🧾</td><td><code>schema_migrations</code></td><td>Tracks applied SQL migrations executed automatically on startup.</td></tr>
</table>

### How incremental multi-tenant fetching works

1. `ListActiveEmployees` loads all active accounts from `employees`.
2. For each employee, `tgclient.New` loads their isolated session file (`session_path`) and `ListFolderChats` locates their configured folder (`folder_name`), caching `access_hash` values per client instance.
3. `GetChatState` loads the existing `(employee_id, peer_id)` cursor (`last_msg_id`, defaulting to `0` on the first run).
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
* Telegram API credentials (`TG_API_ID`, `TG_API_HASH`, fallback `TG_PHONE`, `TG_SESSION`, `TG_FOLDER_NAME`)
* Telegram Bot token (`TG_BOT_TOKEN`)
* LLM API settings (`LLM_BASE_URL`, `LLM_API_KEY`, `LLM_MODEL`)
* PostgreSQL connection settings (e.g., host `127.0.0.1`, port `5435`)

> ⚠️ Never commit `.env`, `session.json`, or anything inside `sessions/` to Git.

**4. Onboard a New Employee**

1. Ask the employee to create the target folder (e.g., `Clients`) in Telegram and add client chats to it.
2. Ask the employee to open your Telegram bot and send `/start` so you can retrieve their `telegram_chat_id`.
3. Generate an isolated MTProto session file for their account:
   ```bash
   go run ./cmd/login -phone="+77001234567" -session="sessions/emp_2.json"
   ```
4. Register the employee in PostgreSQL:
   ```sql
   INSERT INTO employees (full_name, role, telegram_chat_id, folder_name, session_path, is_active)
   VALUES ('Employee Name', 'employee', 123456789, 'Clients', 'sessions/emp_2.json', TRUE);
   ```

**5. Request a Digest from the Bot**

Registered employees can send `/digest` to generate and receive a report for their own Telegram chats. Managers can send `/digest` to run the reader across all active employees and receive the consolidated report. `/help` lists the commands available to the current role. Access is determined from the active employee role in the database.

The CLI remains available for scheduled or manual runs:

```bash
go mod tidy
go run ./cmd/reader
```

Optional CLI flags:
* `-json` — print structured JSON reports to stdout
* `-notify=false` — dry-run without sending Telegram bot messages

### 🧪 Build & Verification

```bash
go build ./...
go vet ./...
```

---

## <font color="#00ADD8">🗺️ Roadmap</font>

- [x] Domain models & port interfaces (`ChatReader`, `StateRepository`, `Summarizer`)
- [x] PostgreSQL schema migrations, `pgxpool` store, and `digest_runs` telemetry
- [x] Folder chat listing, `access_hash` caching, and incremental message retrieval
- [x] OpenAI-compatible `Summarizer` adapter with stage classification (`new`, `waiting_client`, `waiting_us`, `in_negotiation`, `on_hold`, `closed`)
- [x] Multi-tenant employee isolation (`employees` table, per-employee sessions, `cmd/login` CLI onboarding)
- [x] Telegram Bot API delivery for individual employee digests and consolidated manager reports
- [ ] Single persistent MTProto connection per employee run (reusing one `client.Run` session across `ListFolderChats` and all `FetchNewMessages` calls)
- [ ] Bot `/start` self-registration helper and automated scheduling (cron / systemd / Docker worker)

<div align="center">

✨ **Developed by [Tihomir Chobanov](https://github.com/tihomir-chobanov)** ✨

</div>
```