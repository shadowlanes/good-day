# Pulse

Scores humanity's well-being each day from global news headlines, and charts it against the markets.

- `be-go/`: Go API and daily job, with PostgreSQL
- `fe/`: React frontend, built with Vite

## Running locally

1. Create `be-go/.env` and `fe/.env`; the variables are listed in [CLAUDE.md](CLAUDE.md#environment-variables).
2. Start the database and API: `docker compose up pulse-db backend`
3. Start the frontend: `cd fe && npm install && npm run dev`, then open http://localhost:8100

To run the API without Docker, see [be-go/README.md](be-go/README.md).
