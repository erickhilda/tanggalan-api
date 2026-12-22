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
- **Database:** SQLite via [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) (CGO-free)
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

## Getting Started (Local Development)

1. Copy `.env.example` to `.env` and set `ADMIN_PASSWORD` (and adjust `PORT` / `DB_PATH` if needed):

   ```bash
   cp .env.example .env
   # edit .env and set a strong ADMIN_PASSWORD
   ```

2. Initialize and migrate the database:

   ```bash
   make init-db
   make migrate
   ```

3. Run the server:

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

Sync a year directly from an SKB 3 Menteri PDF (or text file):

```bash
go run cmd/api/main.go -sync -year 2025 -file /path/to/skb-2025.pdf
```

## Docker Deployment

Build and start the API (with persistent SQLite data mounted at `./data`):

```bash
docker compose up -d
```

Run the database migration:

```bash
docker compose run --rm migrate
```

The runtime image includes Tesseract (`ind` + `eng`) and Poppler for local OCR. Environment variables (including `ADMIN_PASSWORD`) are loaded from `.env` at runtime via `env_file` and are not baked into the image.
