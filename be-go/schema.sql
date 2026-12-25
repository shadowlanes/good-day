-- Runs at every startup, so every statement must be safe to repeat.
CREATE TABLE IF NOT EXISTS "pulse" (
    "id" TEXT NOT NULL,
    "date" TIMESTAMP(3) NOT NULL,
    "status" TEXT NOT NULL,
    "headlines" JSONB NOT NULL,
    "rationale" TEXT NOT NULL,
    "createdAt" TIMESTAMP(3) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updatedAt" TIMESTAMP(3) NOT NULL,
    "score" DOUBLE PRECISION NOT NULL DEFAULT 5.0,
    "sp500" DOUBLE PRECISION,
    "bitcoin" DOUBLE PRECISION,
    "gold" DOUBLE PRECISION,
    "qqq" DOUBLE PRECISION,
    CONSTRAINT "pulse_pkey" PRIMARY KEY ("id")
);
CREATE UNIQUE INDEX IF NOT EXISTS "pulse_date_key" ON "pulse"("date");

-- "staged" holds a new rating until "pulse rescore -apply"; "previous" is what the day showed before that.
ALTER TABLE "pulse" ADD COLUMN IF NOT EXISTS "staged" JSONB;
ALTER TABLE "pulse" ADD COLUMN IF NOT EXISTS "previous" JSONB;

-- Feed items collected during the day, for the daily check to pick from.
CREATE TABLE IF NOT EXISTS "news_item" (
    "url" TEXT PRIMARY KEY,
    "title" TEXT NOT NULL,
    "description" TEXT NOT NULL,
    "source" TEXT NOT NULL,
    "publishedAt" TIMESTAMP(3) NOT NULL,
    "rank" INTEGER NOT NULL
);

-- One row: the raw rating of a normal day, set by "pulse rescore -apply".
CREATE TABLE IF NOT EXISTS "baseline" (
    "mean" DOUBLE PRECISION NOT NULL,
    "sd" DOUBLE PRECISION NOT NULL
);
