-- name: NewTrackingRecord :one
INSERT INTO
    tracking(created_at, updated_at)
VALUES
    (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP) RETURNING *;

-- name: UpdateTrackingDuration :one
UPDATE
    tracking
SET
    duration_sec = unixepoch('now', 'localtime') - unixepoch(created_at, 'localtime'),
    updated_at = CURRENT_TIMESTAMP
WHERE
    id = ? RETURNING *;

-- name: GetDurationForToday :one
SELECT
    COUNT(id) AS count,
    SUM(duration_sec) AS total
FROM
    tracking
WHERE
    DATE(created_at, 'localtime') = DATE('now', 'localtime');

-- name: GetWeekdayLimitToday :one
SELECT
    *
FROM
    weekday_limits
WHERE
    weekday = strftime('%w', 'now', 'localtime');

-- name: SetWeekdayLimits :exec
UPDATE
    weekday_limits
SET
    limit_minutes = ?,
    updated_at = CURRENT_TIMESTAMP
WHERE
    weekday IN (sqlc.slice('weekdays'));

-- name: GetWeekdayLimits :many
SELECT
    *
FROM
    weekday_limits
ORDER BY
    weekday;

-- name: GetDateLimitToday :one
SELECT
    *
FROM
    date_limits
WHERE
    DATE(limit_date) = DATE('now', 'localtime');

-- name: SetDateLimitToday :one
INSERT INTO
    date_limits(limit_date, limit_minutes)
VALUES
    (DATE('now', 'localtime'), ?) ON CONFLICT(limit_date) DO
UPDATE
SET
    limit_minutes = excluded.limit_minutes,
    updated_at = CURRENT_TIMESTAMP RETURNING *;

-- name: RemoveDateLimitToday :exec
DELETE FROM
    date_limits
WHERE
    DATE(limit_date) = DATE('now', 'localtime');
-- name: GetWeekdayHours :many
SELECT
    *
FROM
    weekday_hours
ORDER BY
    weekday;

-- name: SetWeekdayHours :exec
INSERT INTO
    weekday_hours(weekday, start_minute, end_minute)
VALUES
    (?, ?, ?) ON CONFLICT(weekday) DO
UPDATE
SET
    start_minute = excluded.start_minute,
    end_minute = excluded.end_minute,
    updated_at = CURRENT_TIMESTAMP;

-- name: ClearWeekdayHours :exec
DELETE FROM
    weekday_hours
WHERE
    weekday IN (sqlc.slice('weekdays'));
