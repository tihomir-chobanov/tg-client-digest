<div align="center">

# <font color="#00ADD8">🤖 Telegram Client Digest</font>

**Incremental Telegram Folder Monitor & Chat State Tracker in Go**

[![Go](https://img.shields.io/badge/Go-1.26.1-00ADD8?style=for-the-badge&logo=go&logoColor=white)](https://go.dev/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-17-4169E1?style=for-the-badge&logo=postgresql&logoColor=white)](https://www.postgresql.org/)
[![gotd](https://img.shields.io/badge/gotd/td-MTProto-2CA5E0?style=for-the-badge&logo=telegram&logoColor=white)](https://github.com/gotd/td)
[![pgx](https://img.shields.io/badge/pgx-v5-336791?style=for-the-badge&logo=postgresql&logoColor=white)](https://github.com/jackc/pgx)

Built with **Go (Golang)** using MTProto (`gotd/td`) and **PostgreSQL** (`pgx/v5`) following a clean hexagonal / layered structure (**Domain & Ports ➔ Orchestration Service ➔ Telegram & Postgres Adapters**). Designed to monitor chats inside a target Telegram folder, fetch only new messages incrementally, and persist chat states and run telemetry.

</div>

---

## <font color="#00ADD8">🚀 Technology Stack</font>

| Category | Technology |
|---|---|
| 🧠 **Language** | Go `1.26.1` |
| ✈️ **Telegram MTProto** | `github.com/gotd/td` (userbot client, dialog filters, peer history, session storage) |
| 🗄️ **Database** | PostgreSQL `17` (Dockerized locally, accessed via `jackc/pgx/v5` `pgxpool`) |
| 🧱 **Architecture** | Hexagonal / Layered (`domain`, `digest`, `tgclient`, `store`, `config`) |
| ⚙️ **Configuration** | Environment variables via `.env` (local PostgreSQL typically bound on `127.0.0.1:5435`) |
| 🔄 **Migrations** | Embedded SQL migrations managed by `migrator.go` and tracked in `schema_migrations` |

---

## <font color="#00ADD8">📂 Project Architecture & Decomposition</font>

The application separates core domain models and port interfaces from external adapters (Telegram MTProto and PostgreSQL) and orchestration logic.

```
cmd/reader/main.go ➔ config.Load() ➔ store.New() + RunMigrations() ➔ digest.Service.Run()
                                                                         ├─ tgclient (ListFolderChats, FetchNewMessages)
                                                                         └─ store    (GetChatState, UpsertChatState, RecordDigestRun)
```

| Component | Responsibility |
|---|---|
| `cmd/reader/` | CLI entry point wiring config, PostgreSQL pool, migrations, Telegram client, and digest runner |
| `internal/config/` | Loads `.env` / environment variables and builds the PostgreSQL connection string |
| `internal/domain/` | Core entities (`FolderChat`, `Message`, `ChatState`, `Stage`, `DigestRun`, `DigestReport`) and ports (`ChatReader`, `StateRepository`, `Summarizer`) |
| `internal/tgclient/` | MTProto adapter (`gotd/td`) resolving target Telegram folders, caching peer `access_hash` values, and reading messages in chronological order |
| `internal/store/` | PostgreSQL adapter (`pgxpool`), SQL migration runner (`migrator.go`), and persistence for `client_chats` and `digest_runs` |
| `internal/digest/` | Orchestration service running the incremental `fetch ➔ advance last_msg_id ➔ upsert state ➔ record run` loop |

<details>
<summary>📁 <strong>Project folder structure</strong></summary>

```text
tg-client-digest/
├── cmd/
│   └── reader/
│       └── main.go
├── internal/
│   ├── config/
│   ├── digest/
│   │   └── service.go
│   ├── domain/
│   │   ├── chat.go
│   │   └── digest.go
│   ├── store/
│   │   ├── migrator.go
│   │   └── postgres.go
│   └── tgclient/
│       ├── auth.go
│       └── client.go
├── migrations/
├── .env.example
├── .gitignore
├── docker-compose.yml
├── go.mod
├── go.sum
└── README.md
```

</details>

---

## <font color="#00ADD8">🗄️ Database Schema & Incremental Logic</font>

PostgreSQL stores peer progress and execution history across three main structures:

<table>
<tr><td>💬</td><td><code>client_chats</code></td><td>Tracks each monitored peer (<code>peer_id</code>, <code>peer_type</code>, <code>title</code>, <code>last_msg_id</code>, <code>stage</code>, <code>last_summary</code>, <code>last_activity_at</code>, <code>updated_at</code>).</td></tr>
<tr><td>📊</td><td><code>digest_runs</code></td><td>Records summary metrics per run (<code>folder_name</code>, <code>chats_checked</code>, <code>chats_with_new_msgs</code>, <code>status</code>, <code>error_message</code>, <code>created_at</code>).</td></tr>
<tr><td>🧾</td><td><code>schema_migrations</code></td><td>Tracks applied SQL migrations executed automatically on startup.</td></tr>
</table>

### How incremental fetching works

1. `ListFolderChats` locates the configured folder (`TG_FOLDER_NAME`), resolves peers (`user`, `chat`, `channel`), and caches `access_hash` values for subsequent requests.
2. For each chat, `GetChatState` loads the existing `last_msg_id` from `client_chats` (`0` on the first run).
3. `FetchNewMessages` queries Telegram history with `MinID: afterMsgID` (or `initialLimit` when `afterMsgID == 0`) and returns messages ordered chronologically (`oldest -> newest`).
4. `UpsertChatState` advances `last_msg_id` monotonically (`GREATEST(client_chats.last_msg_id, EXCLUDED.last_msg_id)`) and updates `last_activity_at`.
5. `RecordDigestRun` persists the run outcome (`success`, `partial_error`, or `failed`). On subsequent runs without new activity, `chats_with_new_msgs` is `0`.

---

## <font color="#00ADD8">⚙️ Development Guide</font>

### ▶️ Quick Start

**1. Clone the repository**

```bash
git clone <your-private-repo-url>
cd tg-client-digest
```

**2. Start PostgreSQL**

Start the local PostgreSQL 17 instance (for example via Docker):

```bash
docker compose up -d
```

**3. Configure Environment Variables**

Copy `.env.example` to `.env` and set your Telegram credentials, target folder name, session path, and PostgreSQL connection settings (for example host `127.0.0.1` and port `5435` if mapped to avoid local port collisions).

> ⚠️ Never commit `.env` or your MTProto session file (`session.json`) to Git.

**4. Run the Reader**

```bash
go mod tidy
go run ./cmd/reader
```

On the first execution, migrations are applied, the target Telegram folder is scanned, initial messages are fetched, and rows are written to `client_chats` and `digest_runs`. On the first MTProto login, complete the interactive authentication prompt in the terminal.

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
- [ ] `Summarizer` adapter implementation for conversation summarization and stage classification (`new`, `waiting_client`, `waiting_us`, `in_negotiation`, `on_hold`, `closed`)
- [ ] Scheduled execution / digest delivery integration

<div align="center">

✨ **Developed by [Tihomir Chobanov](https://github.com/tihomir-chobanov)** ✨

</div>