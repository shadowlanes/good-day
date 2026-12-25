# Pulse - Daily Humanity Health Monitor

A full-stack application that analyzes global news headlines daily using AI to generate a "pulse score" representing humanity's overall well-being. Shows the last 7 days of data with beautiful visualizations.

## Git Conventions

- Use [Conventional Commits](https://www.conventionalcommits.org/) format for all commit messages (e.g. `feat:`, `fix:`, `refactor:`, `docs:`, `chore:`)
- Do NOT add `Co-Authored-By` lines to commits

## Architecture Overview

### Tech Stack

**Frontend (`/fe`)**
- React 19 with Vite
- Tailwind CSS for styling
- Recharts for the market chart
- Radix UI components
- Fetches data from API endpoints

**Backend (`/be-go`)**
- Go standard library HTTP server
- PostgreSQL through pgx, no ORM
- Google Gemini Flash over its HTTP API
- robfig/cron for scheduled tasks
- Swagger/OpenAPI documentation (`openapi.json`, edited by hand)

### Database Schema

Defined in `be-go/schema.sql`, table `pulse`:

| Column | Type | Notes |
|---|---|---|
| `id` | text | Primary key |
| `date` | timestamp | Unique |
| `status` | text | "Good" or "Bad" |
| `score` | double | 0.0 - 10.0, default 5.0 |
| `headlines` | jsonb | Up to 10 world news stories, each with its `impact` and `reach` rating |
| `rationale` | text | |
| `sp500`, `gold`, `qqq`, `bitcoin` | double | Market closes, nullable |
| `staged` | jsonb | New rating waiting for `rescore -apply` |
| `previous` | jsonb | Status, score, headlines and rationale from before a rescore |
| `createdAt`, `updatedAt` | timestamp | |

`news_item` holds feed items collected during the day (kept for a week). `baseline` has one row: the mean and
standard deviation of the raw ratings, used to turn a rating into a score.

**Score scale:** 5 is a normal day for the world, and 2 points are one standard deviation. Below 5 is "Bad", otherwise "Good".

## How It Works

### Daily Workflow (Automated)

1. **Cron Job** runs at 23:50 UTC daily (`be-go/main.go`)
2. **Candidates** (`candidates`, `be-go/news.go`)
   - Today: Wikipedia's Current Events page so far, filled up to 20 with the world feed (RSS) stories that most outlets carry.
     Feeds are also collected at 05:50, 11:50 and 17:50 UTC, because some only go back a few hours
   - Past days: Wikipedia's Current Events page
3. **AI Analysis** (`rateDay`, one Gemini request)
   - Gemini Flash-Lite picks the 10 most important stories, rates each for impact (-5 to 5) and reach (1 to 5), and writes the rationale
   - Go code calculates the score: the average impact weighted by reach, compared with the baseline
4. **Database Save** (`be-go/store.go`)
   - Upserts to PostgreSQL
5. **Frontend Display**
   - Fetches scores for the chosen range, and headlines for the last 7 days
   - Shows calendar view with scores
   - Displays detailed analysis on selection

### API Endpoints

**Public Endpoints:**
- `GET /api/pulse/last-7-days` - Complete data for the last 7 days (used by frontend)
- `GET /api/pulse/history?start=YYYY-MM-DD&end=YYYY-MM-DD` - Date, status, score and market prices for a range, without headlines or rationale (used by frontend)
- `GET /api/pulse/details/:date` - Full details for specific date (used by frontend)
- `GET /api/pulse/metrics` - Weekly/monthly statistics
- `GET /api/health` - Health check

**Localhost-Only Endpoints:**
- `POST /api/pulse/trigger-check` - Manually trigger pulse check
  - Validates IP is localhost (127.0.0.1, ::1, ::ffff:127.0.0.1)
  - Body: `{ date?: "YYYY-MM-DD" }` (optional, defaults to today)
  - Returns: `{ status, score, message? }`

**Documentation:**
- Swagger UI available at `/api-docs`

## Project Structure

```
pulse/
├── be-go/                       # Backend
│   ├── main.go                # Startup, cron job, shutdown
│   ├── api.go                 # API endpoints
│   ├── pulse.go               # AI analysis, scoring, daily check
│   ├── news.go                # World feeds, Wikipedia events, shortlist
│   ├── rescore.go             # preview and rescore commands
│   ├── market.go              # Market prices and backfill
│   ├── store.go               # Database access
│   ├── logging.go             # JSON logger and log levels
│   ├── schema.sql             # Database schema, applied at startup
│   ├── openapi.json           # API docs
│   ├── system_prompt.txt      # Gemini prompt
│   ├── pulse_test.go
│   └── .env                   # Environment variables
│
├── fe/                         # Frontend
│   ├── src/
│   │   ├── App.jsx            # Main app component
│   │   ├── components/
│   │   │   ├── PulseCalendar.jsx  # Day picker (list on desktop, week tiles on mobile)
│   │   │   ├── PulseMetrics.jsx   # Average score display
│   │   │   ├── PulseDetail.jsx    # Selected day: score, rationale, headlines
│   │   │   └── MarketCorrelation.jsx # Scores vs market prices
│   │   ├── lib/               # API calls, day details hook, date and score helpers
│   │   └── index.css          # Tailwind + custom styles
│   ├── public/                # Static assets
│   ├── package.json
│   └── .env                   # VITE_API_URL
│
├── pulse-insert.sql           # SQL for migrating local data to production
└── CLAUDE.md                  # This file
```

## Environment Variables

**Backend (`/be-go/.env`):**
```bash
DATABASE_URL="postgresql://user:password@host:port/db?schema=public"
PORT=3001
FRONTEND_URL="http://localhost:8100"
GEMINI_API_KEY="your_gemini_key"
ALPHA_VANTAGE_API_KEY="your_alpha_vantage_key"
```

**Frontend (`/fe/.env`):**
```bash
VITE_API_URL="http://localhost:3001"
```

## Setup & Development

### Backend Setup

```bash
cd be-go

# Development (creates the table on first run)
go run .

# Tests; set TEST_DATABASE_URL to a disposable database to include the end-to-end test
go test ./...
```

### Frontend Setup

```bash
cd fe

# Install dependencies
npm install

# Development
npm run dev  # Runs on http://localhost:8100

# Build for production
npm run build
npm run preview
```

### Docker Database (Local Development)

```bash
docker run -d \
  --name pulse-db \
  -e POSTGRES_USER=user \
  -e POSTGRES_PASSWORD=password \
  -e POSTGRES_DB=pulse_db \
  -p 5432:5432 \
  postgres:17-alpine
```

## Key Implementation Details

### Frontend Data Flow

1. **App.jsx** fetches the chosen range from `/api/pulse/history` into `history` state, on mount and when the range changes
2. **useDayDetails** loads rationale and headlines: the last 7 days on mount, older days from `/api/pulse/details/:date` when opened. Keep these large fields out of the history response
3. **PulseCalendar** lists every calendar day in the chosen range (7, 30, 90, 180 or 365 days), even without data
4. User picks a day in the calendar or taps a chart bar → updates `selectedDate`
5. **App.jsx** finds the matching day in `history`, falling back to the latest
6. **PulseDetail** shows its score, status (Stable/Unstable), rationale with linked headline numbers, and headlines

### Frontend Visual Style ("Ember")

- Dark only. Colour tokens live in `@theme` in `fe/src/index.css`; use them instead of raw hex values
- Inter throughout, with heavy tight numerals for scores (`numeral` utility)
- Square corners, one thick rule under the header, hairline dividers, no glows or gradients
- One accent colour. In data it means a score below 5 or an "Unstable" day

### Backend Service Logic

**`runDailyCheck` (`be-go/pulse.go`):**
1. Normalize date to midnight UTC
2. Check if entry exists in database
3. If exists: return existing data
4. If not:
   - Collect candidate stories
   - Have Gemini pick and rate them
   - Calculate the score
   - Save to database
   - Return result

### Rescoring

```bash
cd be-go
go run . preview -days 30 -out preview.json  # rate past days into a file, without a database
go run . rescore                             # rate stored days that have no rating; the site does not change yet
go run . rescore -apply                      # measure the baseline and switch every day to its new score
```

In production, run `pulse rescore` in the backend container. It uses one Gemini request per day, saves each day,
and can be stopped and run again. After changing `system_prompt.txt`, scores no longer match the baseline.

### CORS Configuration

Backend has CORS enabled for `FRONTEND_URL` environment variable:
See `cors` in `be-go/api.go`.

### Security Features

- Localhost-only trigger endpoint with IP validation
- Environment-based CORS configuration
- Parameterised queries (SQL injection protection)
- No static file generation (removed for security/simplicity)

## Recent Changes (Migration from Static to API)

### What Was Removed
- ❌ Static HTML page generation (`generateStaticPage()`)
- ❌ Static JSON file generation (`generatePulseDataJson()`)
- ❌ Handlebars templating engine
- ❌ File system operations for static content
- ❌ "View Full Report" button linking to static HTML

### What Was Added
- ✅ New API endpoint: `GET /api/pulse/last-7-days`
- ✅ Frontend fetches from API instead of static JSON
- ✅ Localhost-only security for trigger endpoint
- ✅ Enhanced error handling with loading/error states
- ✅ Cleaner service code (database-only operations)

### Migration Benefits
- No manual JSON file updates needed
- Real-time data from database
- Simpler deployment (no static file sync)
- Better scalability
- Single source of truth (PostgreSQL)

## Database Migration

To migrate local database data to production:

```bash
# 1. Export data from local database (already done in pulse-insert.sql)
# 2. Connect to production database
psql <production-database-url>

# 3. Run the insert script
\i /path/to/pulse-insert.sql

# 4. Verify
SELECT COUNT(*) FROM "Pulse";
```

The `pulse-insert.sql` file uses `ON CONFLICT` clauses, so it's safe to run multiple times.

## Common Tasks

### Manually Trigger a Pulse Check

```bash
curl -X POST http://localhost:3001/api/pulse/trigger-check \
  -H "Content-Type: application/json" \
  -d '{"date": "2026-01-04"}'
```

### Query Database Directly

```bash
psql $DATABASE_URL
```

### View Logs

The backend logs JSON lines to stdout with `log/slog`, so Dozzle can filter by `level`:
- `ERROR`: the daily check, a request (500), the database or startup failed
- `WARN`: the app carried on (a feed failed, a retry, an incomplete backfill, work cancelled by a deploy)
- `INFO`: normal progress

Return errors and let the caller log them once, with `logFailure` (`be-go/logging.go`).

Backend logs include:
- Feed items and candidate counts
- AI analysis results
- Database save confirmations
- Cron job execution times

### Change the Schema

There is no migration tool. Edit `be-go/schema.sql`, which runs at every startup, using statements that are
safe to repeat (such as `ALTER TABLE "pulse" ADD COLUMN IF NOT EXISTS ...`).

## Troubleshooting

### Frontend not loading data
- Check `VITE_API_URL` in `/fe/.env`
- Verify backend is running on correct port
- Check browser console for CORS errors
- Ensure database has data for last 7 days

### Cron job not running
- Check system time vs. UTC (cron uses UTC)
- Verify cron is initialized in `be-go/main.go`
- Check logs for errors
- Test manually via trigger endpoint

### Database connection issues
- Verify `DATABASE_URL` format
- Check PostgreSQL is running
- Ensure database exists

### AI analysis failing
- Verify `GEMINI_API_KEY` is valid
- Check API quota/rate limits
- Test with smaller headline set
- Check the backend logs

## Production Deployment Checklist

### Backend
- [ ] Set production `DATABASE_URL`
- [ ] Set correct `FRONTEND_URL` for CORS
- [ ] Add the API keys (GEMINI_API_KEY, ALPHA_VANTAGE_API_KEY)
- [ ] Set `PORT` environment variable
- [ ] Verify cron job timezone (should be UTC)
- [ ] Test trigger endpoint is blocked from non-localhost

### Frontend
- [ ] Set production `VITE_API_URL`
- [ ] Run `npm run build`
- [ ] Deploy `dist` folder to static host
- [ ] Test CORS from production domain
- [ ] Verify loading and error states work

### Database
- [ ] PostgreSQL 12+ recommended
- [ ] Start the backend once to create the table
- [ ] Import historical data from `pulse-insert.sql`
- [ ] Set up automated backups
- [ ] Monitor connection pool limits

## API Rate Limits

- **Google Gemini**: about 500 requests/day and 15/minute for Flash-Lite (free tier, shared by everything that uses the key)
- **Wikipedia**: no fixed limit, but it answers bursts with 429; ask for up to 50 days in one request

Consider these when running manual checks or backfilling data.

## Future Enhancements Ideas

- Add user authentication for trigger endpoint
- Implement caching layer (Redis)
- Add more news sources for diversity
- Create admin dashboard
- Export data to CSV/JSON
- Add data visualization charts
- Implement webhook notifications
- Add multiple AI providers for redundancy

## Support & Documentation

- Swagger API docs: `http://localhost:3001/api-docs`
- Google Gemini: https://ai.google.dev/docs

---

**Last Updated**: 2026-01-04
**Current Version**: 1.0.0 (Post-static migration)
