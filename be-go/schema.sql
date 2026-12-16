-- Same shape as be/prisma/migrations. A no-op on a database Prisma already set up.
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
