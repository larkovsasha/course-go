package trip

import (
	"context"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	domaintrip "github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/infra/postgres"
)

func (r *Repository) AdvanceLastPosition(ctx context.Context, id uuid.UUID, recordedAt time.Time) error {
	const query = `
		UPDATE trips
		SET last_position_at = GREATEST(last_position_at, $2::timestamptz)
		WHERE id = $1 AND status = 'active'`
	executor := postgres.GetExecutor(ctx, r.pool)
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	tag, err := executor.Exec(queryCtx, query, id, recordedAt)
	if err != nil {
		return fmt.Errorf("advance last trip position: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return r.activeTripUpdateError(ctx, id)
	}
	return nil
}

func (r *Repository) InsertPosition(ctx context.Context, position domaintrip.Position) (domaintrip.Position, error) {
	const query = `
		INSERT INTO trip_positions (trip_id, latitude, longitude, recorded_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id, trip_id, latitude, longitude, recorded_at`
	executor := postgres.GetExecutor(ctx, r.pool)
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	err := executor.QueryRow(queryCtx, query, position.TripID, position.Latitude, position.Longitude, position.RecordedAt).
		Scan(&position.ID, &position.TripID, &position.Latitude, &position.Longitude, &position.RecordedAt)
	if err != nil {
		return domaintrip.Position{}, fmt.Errorf("insert trip position: %w", err)
	}
	return position, nil
}

func (r *Repository) ListPositions(ctx context.Context, id uuid.UUID, filter domaintrip.PositionFilter) ([]domaintrip.Position, error) {
	query := sq.Select("id", "trip_id", "latitude", "longitude", "recorded_at").
		From("trip_positions").Where(sq.Eq{"trip_id": id}).
		OrderBy("recorded_at ASC", "id ASC").PlaceholderFormat(sq.Dollar)
	if filter.From != nil {
		query = query.Where(sq.GtOrEq{"recorded_at": *filter.From})
	}
	if filter.To != nil {
		query = query.Where(sq.LtOrEq{"recorded_at": *filter.To})
	}
	if filter.Limit > 0 {
		query = query.Limit(filter.Limit)
	}
	sql, args, err := query.ToSql()
	if err != nil {
		return nil, fmt.Errorf("build trip positions query: %w", err)
	}
	executor := postgres.GetExecutor(ctx, r.pool)
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	rows, err := executor.Query(queryCtx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query trip positions: %w", err)
	}
	positions, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domaintrip.Position])
	if err != nil {
		return nil, fmt.Errorf("read trip positions: %w", err)
	}
	return positions, nil
}

const staleTripsFirstQuery = `
	SELECT id, driver_id, COALESCE(last_position_at, started_at) AS freshness_at,
	       statement_timestamp() - $2::interval AS cutoff
	FROM trips
	WHERE status = 'active'
	  AND COALESCE(last_position_at, started_at) < statement_timestamp() - $2::interval
	ORDER BY freshness_at ASC, id ASC
	LIMIT $1`

const staleTripsContinuationQuery = `
	SELECT id, driver_id, COALESCE(last_position_at, started_at) AS freshness_at,
	       $2::timestamptz AS cutoff
	FROM trips
	WHERE status = 'active'
	  AND COALESCE(last_position_at, started_at) < $2::timestamptz
	  AND (COALESCE(last_position_at, started_at), id) > ($3::timestamptz, $4::uuid)
	ORDER BY freshness_at ASC, id ASC
	LIMIT $1`

func (r *Repository) FindStaleTrips(
	ctx context.Context, staleAfter time.Duration, batchSize int, cursor *domaintrip.StaleTripCursor,
) (domaintrip.StaleTripPage, error) {
	executor := postgres.GetExecutor(ctx, r.pool)
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	threshold := pgtype.Interval{Microseconds: staleAfter.Microseconds(), Valid: true}
	query, args := staleTripsFirstQuery, []any{batchSize, threshold}
	if cursor != nil {
		query = staleTripsContinuationQuery
		args = []any{batchSize, cursor.Cutoff, cursor.FreshnessAt, cursor.TripID}
	}
	rows, err := executor.Query(queryCtx, query, args...)
	if err != nil {
		return domaintrip.StaleTripPage{}, fmt.Errorf("query stale trip batch: %w", err)
	}
	defer rows.Close()

	var page domaintrip.StaleTripPage
	var cutoff time.Time
	for rows.Next() {
		var candidate domaintrip.StaleTrip
		if err := rows.Scan(&candidate.TripID, &candidate.DriverID, &candidate.FreshnessAt, &cutoff); err != nil {
			return domaintrip.StaleTripPage{}, fmt.Errorf("scan stale trip: %w", err)
		}
		page.Trips = append(page.Trips, candidate)
	}
	if err := rows.Err(); err != nil {
		return domaintrip.StaleTripPage{}, fmt.Errorf("read stale trip batch: %w", err)
	}
	if len(page.Trips) > 0 && len(page.Trips) == batchSize {
		last := page.Trips[len(page.Trips)-1]
		page.Next = &domaintrip.StaleTripCursor{Cutoff: cutoff, FreshnessAt: last.FreshnessAt, TripID: last.TripID}
	}
	return page, nil
}
