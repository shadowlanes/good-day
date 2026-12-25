package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

// jsTime marshals like JavaScript's Date.toISOString: UTC with exactly 3 decimals.
type jsTime struct{ time.Time }

const jsTimeLayout = "2006-01-02T15:04:05.000Z"

func (t jsTime) MarshalJSON() ([]byte, error) {
	return []byte(t.UTC().Format(`"` + jsTimeLayout + `"`)), nil
}

// Market holds closing prices; nil means the value is missing.
type Market struct {
	SP500   *float64 `json:"sp500"`
	Gold    *float64 `json:"gold"`
	QQQ     *float64 `json:"qqq"`
	Bitcoin *float64 `json:"bitcoin"`
}

// Pulse is a full row. Field order is the JSON key order of the API.
type Pulse struct {
	ID        string          `json:"id"`
	Date      jsTime          `json:"date"`
	Status    string          `json:"status"`
	Score     float64         `json:"score"`
	Headlines json.RawMessage `json:"headlines"`
	Rationale string          `json:"rationale"`
	Market
	CreatedAt jsTime `json:"createdAt"`
	UpdatedAt jsTime `json:"updatedAt"`
}

// PulseSummary is a day without its headlines and rationale, which make up most of a row.
type PulseSummary struct {
	Date   jsTime  `json:"date"`
	Status string  `json:"status"`
	Score  float64 `json:"score"`
	Market
}

type MarketRow struct {
	Date time.Time
	Market
}

type Store struct{ pool *pgxpool.Pool }

// poolConfig accepts a Prisma DATABASE_URL. Prisma-only parameters must be removed:
// pgx would forward them to Postgres, which rejects the connection.
func poolConfig(databaseURL string) (*pgxpool.Config, error) {
	u, err := url.Parse(databaseURL)
	if err != nil {
		return nil, errors.New("DATABASE_URL is not a valid URL") // the parse error would print the password
	}
	q := u.Query()
	schema, limit, pgbouncer := q.Get("schema"), q.Get("connection_limit"), q.Get("pgbouncer") == "true"
	for _, p := range []string{"schema", "connection_limit", "pool_timeout", "socket_timeout", "pgbouncer",
		"statement_cache_size", "sslaccept", "sslidentity", "max_connection_lifetime", "max_idle_connection_lifetime"} {
		q.Del(p)
	}
	u.RawQuery = q.Encode()

	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return nil, err
	}
	if schema != "" && schema != "public" {
		cfg.ConnConfig.RuntimeParams["search_path"] = pgx.Identifier{schema}.Sanitize()
	}
	if n, err := strconv.ParseInt(limit, 10, 32); err == nil && n > 0 {
		cfg.MaxConns = int32(n)
	}
	if pgbouncer {
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
	return cfg, nil
}

func openStore(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := poolConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// No arguments, simple protocol: runs the multi-statement file as is.
	if _, err := pool.Exec(ctx, schemaSQL, pgx.QueryExecModeSimpleProtocol); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool}, nil
}

const pulseColumns = `"id","date","status","score","headlines","rationale","sp500","gold","qqq","bitcoin","createdAt","updatedAt"`

func scanPulse(row pgx.CollectableRow) (p Pulse, err error) {
	err = row.Scan(&p.ID, &p.Date.Time, &p.Status, &p.Score, &p.Headlines, &p.Rationale,
		&p.SP500, &p.Gold, &p.QQQ, &p.Bitcoin, &p.CreatedAt.Time, &p.UpdatedAt.Time)
	return
}

func (s *Store) pulsesSince(ctx context.Context, since time.Time) ([]Pulse, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+pulseColumns+` FROM "pulse" WHERE "date" >= $1 ORDER BY "date"`, since.UTC())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanPulse)
}

// pulseByDate returns nil when there is no entry.
func (s *Store) pulseByDate(ctx context.Context, date time.Time) (*Pulse, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+pulseColumns+` FROM "pulse" WHERE "date" = $1`, date.UTC())
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, scanPulse)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// summaries treats a nil bound as open.
func (s *Store) summaries(ctx context.Context, start, end *time.Time) ([]PulseSummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT "date","status","score","sp500","gold","qqq","bitcoin" FROM "pulse"
		WHERE ($1::timestamp IS NULL OR "date" >= $1) AND ($2::timestamp IS NULL OR "date" <= $2)
		ORDER BY "date"`, start, end)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (p PulseSummary, err error) {
		err = row.Scan(&p.Date.Time, &p.Status, &p.Score, &p.SP500, &p.Gold, &p.QQQ, &p.Bitcoin)
		return
	})
}

func (s *Store) marketGapsSince(ctx context.Context, since time.Time) ([]MarketRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT "date","sp500","gold","qqq","bitcoin" FROM "pulse"
		WHERE "date" >= $1 AND ("sp500" IS NULL OR "gold" IS NULL OR "qqq" IS NULL OR "bitcoin" IS NULL)
		ORDER BY "date"`, since.UTC())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (m MarketRow, err error) {
		err = row.Scan(&m.Date, &m.SP500, &m.Gold, &m.QQQ, &m.Bitcoin)
		return
	})
}

// updateMarket writes the non-nil values and leaves the others unchanged.
func (s *Store) updateMarket(ctx context.Context, date time.Time, m Market) error {
	_, err := s.pool.Exec(ctx, `UPDATE "pulse" SET "sp500"=COALESCE($2,"sp500"), "gold"=COALESCE($3,"gold"),
		"qqq"=COALESCE($4,"qqq"), "bitcoin"=COALESCE($5,"bitcoin"), "updatedAt"=$6 WHERE "date"=$1`,
		date.UTC(), m.SP500, m.Gold, m.QQQ, m.Bitcoin, nowMillis())
	return err
}

func (s *Store) savePulse(ctx context.Context, date time.Time, result CheckResult, rating DayRating, m Market) error {
	headlines, err := json.Marshal(rating.Headlines)
	if err != nil {
		return err
	}
	now := nowMillis()
	_, err = s.pool.Exec(ctx, `INSERT INTO "pulse" (`+pulseColumns+`)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7,$8,$9,$10,$11,$11)
		ON CONFLICT ("date") DO UPDATE SET "status"=EXCLUDED."status", "score"=EXCLUDED."score",
			"headlines"=EXCLUDED."headlines", "rationale"=EXCLUDED."rationale", "sp500"=EXCLUDED."sp500",
			"gold"=EXCLUDED."gold", "qqq"=EXCLUDED."qqq", "bitcoin"=EXCLUDED."bitcoin", "updatedAt"=EXCLUDED."updatedAt"`,
		newID(now), date.UTC(), result.Status, result.Score, string(headlines), rating.Rationale,
		m.SP500, m.Gold, m.QQQ, m.Bitcoin, now)
	return err
}

// addNews keeps the first version of each item, with its best rank so far, and drops items
// older than a week.
func (s *Store) addNews(ctx context.Context, articles []Article) error {
	batch := &pgx.Batch{}
	for _, a := range articles {
		batch.Queue(`INSERT INTO "news_item" ("url","title","description","source","publishedAt","rank")
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT ("url") DO UPDATE SET "rank"=LEAST("news_item"."rank", EXCLUDED."rank")`,
			a.URL, a.Title, a.Description, a.Source.Name, a.PublishedAt.UTC(), a.rank)
	}
	batch.Queue(`DELETE FROM "news_item" WHERE "publishedAt" < $1`, time.Now().UTC().AddDate(0, 0, -7))
	return s.pool.SendBatch(ctx, batch).Close()
}

func (s *Store) newsOn(ctx context.Context, date time.Time) ([]Article, error) {
	rows, err := s.pool.Query(ctx, `SELECT "title","url","description","source","publishedAt","rank" FROM "news_item"
		WHERE "publishedAt" >= $1 AND "publishedAt" < $2 ORDER BY "publishedAt","url"`, date.UTC(), date.UTC().AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (a Article, err error) {
		err = row.Scan(&a.Title, &a.URL, &a.Description, &a.Source.Name, &a.PublishedAt.Time, &a.rank)
		return
	})
}

func (s *Store) baseline(ctx context.Context) (Baseline, error) {
	var b Baseline
	err := s.pool.QueryRow(ctx, `SELECT "mean","sd" FROM "baseline"`).Scan(&b.Mean, &b.SD)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultBaseline, nil
	}
	return b, err
}

// rated matches rows whose headlines already carry ratings: those saved by the current daily check.
const rated = `jsonb_path_exists("headlines", '$[*].reach')`

func (s *Store) unratedDays(ctx context.Context) ([]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT "date" FROM "pulse" WHERE "staged" IS NULL AND NOT `+rated+` ORDER BY "date"`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[time.Time])
}

func (s *Store) stageRating(ctx context.Context, date time.Time, r DayRating) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE "pulse" SET "staged"=$2::jsonb WHERE "date"=$1`, date.UTC(), string(data))
	return err
}

// applyRatings replaces the shown result of every staged day and rescores the days that
// were already rated, all against a new baseline. What a staged day showed before is kept
// in "previous".
func (s *Store) applyRatings(ctx context.Context) (b Baseline, n int, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT "date", COALESCE("staged", jsonb_build_object('headlines',"headlines",'rationale',"rationale")),
			"staged" IS NOT NULL FROM "pulse" WHERE "staged" IS NOT NULL OR `+rated+` FOR UPDATE`)
		if err != nil {
			return err
		}
		type day struct {
			date   time.Time
			rating DayRating
			staged bool
		}
		days, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (d day, err error) {
			err = row.Scan(&d.date, &d.rating, &d.staged)
			return
		})
		if err != nil {
			return err
		}
		raw := make([]float64, len(days))
		for i, d := range days {
			raw[i] = d.rating.raw()
		}
		if b, err = measureBaseline(raw); err != nil {
			return err
		}
		for i, d := range days {
			headlines, err := json.Marshal(d.rating.Headlines)
			if err != nil {
				return err
			}
			score := b.score(raw[i])
			if _, err := tx.Exec(ctx, `UPDATE "pulse" SET
				"previous"=CASE WHEN $6 THEN COALESCE("previous", jsonb_build_object('status',"status",'score',"score",
					'headlines',"headlines",'rationale',"rationale")) ELSE "previous" END,
				"status"=$2, "score"=$3, "headlines"=$4::jsonb, "rationale"=$5, "staged"=NULL, "updatedAt"=$7 WHERE "date"=$1`,
				d.date, statusFor(score), score, string(headlines), d.rating.Rationale, d.staged, nowMillis()); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM "baseline"`); err != nil {
			return err
		}
		n = len(days)
		_, err = tx.Exec(ctx, `INSERT INTO "baseline" ("mean","sd") VALUES ($1,$2)`, b.Mean, b.SD)
		return err
	})
	return b, n, err
}

func nowMillis() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

// newID matches the format of existing IDs (cuid): "c", a base-36 timestamp, 16 base-36 characters.
func newID(now time.Time) string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails; crashes the program instead
	for i := range b {
		b[i] = digits[int(b[i])%len(digits)]
	}
	return fmt.Sprintf("c%s%s", strconv.FormatInt(now.UnixMilli(), 36), b)
}
