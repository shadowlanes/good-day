# Pulse backend (Go)

A like-for-like port of `../be`: same endpoints, JSON, environment variables, port and database.

```bash
cp ../be/.env .env
go run .
go test ./...   # set TEST_DATABASE_URL to a disposable database to include the end-to-end test
```

## Deploying on Coolify

Change the base directory from `/be` to `/be-go` and the watch path from `be/**` to `be-go/**`.
Change them back to return to Node. Both versions work on the same database, so avoid schema
changes while both exist.

## Differences from Node

- The startup market backfill runs in the background instead of delaying startup.
- `schema.sql` creates the table if it is missing. Prisma's migration history is never touched.
- URL paths are case-sensitive.
- 4xx pages for unusable request bodies no longer include a stack trace.
- `/api-docs` loads the Swagger UI assets from unpkg.com.
- `npm run setup` (mock data) exists only in `../be`.
