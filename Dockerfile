# syntax=docker/dockerfile:1

### STAGE 1: Build application ###
FROM golang:1.24 AS builder

WORKDIR /app

# Copy go files and download dependencies
COPY go.mod go.sum ./
RUN go mod download

# Copy the rest of the code
COPY . .

# Build static binary for Linux
RUN CGO_ENABLED=0 GOOS=linux go build -o server ./cmd/api/main.go

### STAGE 2: Migration-only image ###
FROM golang:1.24 AS migrator

WORKDIR /app

# Install goose (pinned to a Go 1.24-compatible version)
RUN go install github.com/pressly/goose/v3/cmd/goose@v3.24.1

# Copy all needed files
COPY . .

# Mark scripts executable
RUN chmod +x ./scripts/*.sh

ENTRYPOINT ["/bin/bash", "./scripts/init_db.sh"]

### STAGE 3: Final runtime image ###
FROM debian:bookworm-slim AS runtime

WORKDIR /app

# Install minimal OCR/PDF dependencies and CA certificates
RUN apt-get update && apt-get install -y --no-install-recommends \
    poppler-utils \
    tesseract-ocr \
    tesseract-ocr-ind \
    ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# Copy built binary, start script, and SQL files
COPY --from=builder /app/server /app/server
COPY --from=builder /app/start.sh /app/start.sh
COPY --from=builder /app/sql /app/sql

RUN chmod 0755 /app/server /app/start.sh

USER 65532:65534

EXPOSE 8080 8081

ENTRYPOINT ["/app/start.sh"]
