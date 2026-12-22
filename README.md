# tanggalan-api

Indonesian National Holidays & Cuti Bersama API built from official **SKB 3 Menteri** PDFs.

## Overview

`tanggalan-api` is a Go-based REST API with:

- An embedded **public annual calendar** at `/` (read-only).
- A **private operator dashboard** at `/admin` for uploading SKB 3 Menteri PDFs, reviewing/editing parsed dates interactively, and publishing them.

Holiday data is parsed directly from official SKB 3 Menteri PDFs. When a PDF contains selectable text, it is parsed directly; when it is scanned, pages are rendered and processed with **Tesseract TSV OCR** using Ghostscript (`gs`) or Poppler (`pdftoppm`). The entire pipeline is 100% local, fast, and deterministic — no LLM or external scraping.

## Tech Stack

- **Language:** Go 1.24
- **Routing:** [go-chi/chi](https://github.com/go-chi/chi)
- **Database:** SakuDB (managed SQLite over HTTP JSON API) with local SQLite via [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) as automatic fallback (CGO-free)
- **Queries:** [sqlc](https://sqlc.dev/)
- **Migrations:** [goose](https://github.com/pressly/goose)
- **PDF/OCR:** `github.com/ledongthuc/pdf`, Tesseract TSV, Ghostscript or Poppler
- **Web UI:** Embedded HTML/CSS/JS via `embed.FS`

## Prerequisites

- **Go 1.24+**
- **Tesseract** with `ind` or `eng` traineddata (`tesseract-ocr` + `tesseract-ocr-ind`)
- **Ghostscript (`gs`) or Poppler (`pdftoppm`)**
- **Make**
- **Docker** & **Docker Compose** (optional)

## Database Configuration

The API automatically selects its database backend from environment variables:

- **SakuDB (primary):** set `SAKUDB_URL` (for example `https://sakudb.example.com`), `SAKUDB_DATABASE` (for example `tanggalan`), `SAKUDB_BRANCH` (defaults to `main`), and `SAKUDB_TOKEN`. SakuDB is accessed over its HTTP JSON API using the Go stdlib only.
- **Local SQLite (fallback):** leave `SAKUDB_URL` empty to use a local SQLite file at `DB_PATH` (default `./data/dev.db`).

The schema (`events` table) is initialized automatically on startup for both backends.

## Getting Started (Local Development)

1. Copy `.env.example` to `.env` and configure it:

   ```bash
   cp .env.example .env
   # edit .env: set ADMIN_PASSWORD and either fill in SakuDB credentials
   # or leave SAKUDB_URL empty to use local SQLite at DB_PATH
   ```

2. Run the server (the database schema is created automatically):

   ```bash
   make run
   ```

   Or with live reload:

   ```bash
   make watch
   ```

## Web Interface

- `GET /` — Public annual calendar (read-only).
- `GET /admin` — Private operator dashboard: login with `ADMIN_PASSWORD`, upload a PDF for a year, review/edit the parsed calendar interactively, then **Save & Publish**.

## API Endpoints

### Public

- `GET /api?year=2025` — All events for a year.
- `GET /api?year=2025&month=4` — Events for a specific month (1–12).
- `GET /api/years` — Available years (newest first).

Example response for `GET /api?year=2025`:

```json
[
  {
    "id": 1,
    "title": "Tahun Baru 2025 Masehi",
    "date": "2025-01-01",
    "is_national_holiday": true
  }
]
```

### Private Operator

Requires `ADMIN_PASSWORD` to be configured. Authenticate with a cookie session via `/admin/api/login`, or send `Authorization: Bearer <ADMIN_PASSWORD>`, or use HTTP Basic Auth (password as the secret).

- `POST /admin/api/login` — Body `{"password":"..."}`; sets session cookie.
- `POST /admin/api/logout` — Clears session.
- `GET /admin/api/me` — Returns authentication status.
- `POST /admin/api/parse` — Multipart upload with `file` (`.pdf` or `.txt`) and `year`; preview only, does not modify the database.
- `PUT /admin/api/events/{year}` — Body `{"events":[{"date":"YYYY-MM-DD","title":"...","is_national_holiday":true}]}`; transactionally replaces all events for that year and publishes them.

## CLI Sync

Sync a year directly from an SKB 3 Menteri PDF (or text file). It uses the same `SAKUDB_*` / `DB_PATH` backend selection as the server:

```bash
go run cmd/api/main.go -sync -year 2025 -file /path/to/skb-2025.pdf
```

## Docker Deployment

Build and start the API. The schema is initialized automatically on startup, so `tanggalan-api` starts directly as a single container:

```bash
docker compose up -d
```

When using local SQLite and you prefer running goose migrations manually instead of automatic schema initialization, the migration service is opt-in:

```bash
docker compose --profile local-migrate run --rm migrate
```

The runtime image includes Tesseract (`ind` + `eng`) and Poppler for local OCR. Environment variables (including `ADMIN_PASSWORD` and `SAKUDB_*`) are loaded from `.env` at runtime via `env_file` and are not baked into the image.

## Dual-Listener Mode (Public / Operator Isolation)

For production deployments where the operator dashboard should not be exposed on the public ingress, set `OPERATOR_PORT` (for example `OPERATOR_PORT=8081`) alongside `PORT=8080`. The server then starts two separate HTTP listeners:

- **Public (`PORT`, e.g. `:8080`)** — public calendar (`/`, `/assets/depth.css`) and read-only API (`/api`, `/api/years`); no `/admin*` routes are registered.
- **Operator (`OPERATOR_PORT`, e.g. `:8081`)** — dashboard (`/`, `/admin`), public assets/API, and `/admin/api/*`; keep this port private behind your internal network or VPN/tailnet.

For local development, leave `OPERATOR_PORT=` empty to keep the combined single-port listener on `PORT` (`:8080`).
