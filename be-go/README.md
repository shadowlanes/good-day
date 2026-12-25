# Pulse backend

Go API, daily pulse check and market backfill, on PostgreSQL.

```bash
go run .        # reads .env; the variables are listed in ../CLAUDE.md
go test ./...   # set TEST_DATABASE_URL to a disposable database to include the end-to-end test

go run . preview         # rate the last 30 days into preview.json, without a database
go run . rescore         # rate stored days that have no rating yet; the site does not change
go run . rescore -apply  # switch every day to its new score
```

## Notes

- `schema.sql` runs at startup and creates the table if it is missing. There is no migration tool, so
  a schema change needs an idempotent statement there (such as `ADD COLUMN IF NOT EXISTS`).
- `DATABASE_URL` may contain Prisma parameters such as `?schema=public`, left from the earlier Node
  backend.
- Market gaps in the last 90 days are filled in the background at startup and after the daily check.
- `/api-docs` loads the Swagger UI assets from unpkg.com.

On Coolify, the base directory is `/be-go` and the watch path is `be-go/**`.
