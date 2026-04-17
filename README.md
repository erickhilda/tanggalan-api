# Project tanggalan-api

The **Unofficial API** to get data of Indonesian holidays and annual events by scraping [tanggalan.com](https://tanggalan.com).

## Overview

`tanggalan-api` is a Go-based RESTful service that provides structured JSON data for Indonesian national holidays and significant events. It works by fetching HTML from the target website, parsing the specific event tables using `goquery`, expanding date ranges (e.g., "2 - 4 April" becomes three distinct events), and storing the results in a local SQLite database for fast retrieval.

## Tech Stack

- **Language:** Go
- **Routing:** [go-chi/chi](https://github.com/go-chi/chi)
- **Database:** SQLite (via [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) for CGO-free setup)
- **Database Management:** [sqlc](https://sqlc.dev/) for type-safe database code generation
- **Migrations:** [goose](https://github.com/pressly/goose)
- **Web Scraping:** [PuerkitoBio/goquery](https://github.com/PuerkitoBio/goquery)

## Prerequisites

- **Go** (version 1.22+)
- **Make** (for running Makefile commands)
- **Docker** & **Docker Compose** (Optional, for containerized deployment)

## Getting Started (Local Development)

These instructions will get you a copy of the project up and running on your local machine for development and testing purposes.

1. **Clone the repository:**

    ```bash
    git clone <repository-url>
    cd tanggalan-api
    ```

2. **Initialize the Database:**
    This script creates the SQLite database file and prepares the environment.

    ```bash
    make init-db
    ```

3. **Run Migrations:**
    Apply the necessary database schemas.

    ```bash
    make migrate
    ```

4. **Run the Application:**
    Start the server on default port (typically 8080 depending on `.env` configuration).

    ```bash
    make run
    ```

    Alternatively, for **live reload** during development, you can use:

    ```bash
    make watch
    ```

    _(Note: If `air` is not installed, the `Makefile` will prompt to install it for you)._

## API Endpoints

The API interacts with query parameters to filter events by `month` and `year`. Note that the month parameter expects numeric values (e.g., `1` for January, `12` for December).

### 1. Retrieve Events

- **Endpoint:** `GET /api`
- **Query Parameters:**
  - `month` (required): The numeric month (1-12).
  - `year` (required): The 4-digit year.
- **Example:** `GET /api?month=4&year=2024`

## CLI Commands

To keep the synchronization process secure and private, it is triggered via a CLI command instead of a public endpoint.

### Sync / Scrape Events

Triggers the web scraper to fetch data for the specified month/year from `tanggalan.com` and stores it in the database.

**Sync a specific month:**
```bash
go run cmd/api/main.go -sync -month 4 -year 2024
```

**Sync an entire year:**
```bash
go run cmd/api/main.go -sync -year 2024
```

- `-sync` (required to run the CLI instead of the web server)
- `-year` (required): The 4-digit year.
- `-month` (optional): The numeric month (1-12). If omitted, the tool will sync all 12 months for the given year.

## Docker Deployment

You can quickly deploy the API and its database using Docker Compose.

```bash
docker-compose up -d
```

This command will build the image based on the provided `Dockerfile` and start the service in the background, mapping the necessary ports and volumes.
