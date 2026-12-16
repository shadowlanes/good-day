import { prisma } from "./lib/prisma";
import { backfillMarket } from "./services/market-backfill.service";

backfillMarket()
  .catch((e) => {
    console.error("Backfill failed:", e);
    process.exit(1);
  })
  .finally(async () => {
    await prisma.$disconnect();
  });
