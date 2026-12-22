-- name: InsertEvent :exec
INSERT INTO events (title, date, is_national_holiday)
VALUES (?, ?, ?)
ON CONFLICT(title, date) DO NOTHING;

-- name: GetEventsByMonthAndYear :many
SELECT * FROM events
WHERE strftime('%Y', date) = @year
  AND strftime('%m', date) = @month
ORDER BY date ASC;

-- name: GetEventsByYear :many
SELECT * FROM events
WHERE strftime('%Y', date) = @year
ORDER BY date ASC;

-- name: GetAvailableYears :many
SELECT DISTINCT strftime('%Y', date) AS year FROM events ORDER BY year DESC;

-- name: DeleteEventsByYear :exec
DELETE FROM events WHERE strftime('%Y', date) = @year;
