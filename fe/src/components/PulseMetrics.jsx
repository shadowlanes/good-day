import React from "react";
import { getVibeLabel } from "../lib/colorUtils";
import { formatDate } from "../lib/dates";

function compare(latest, average) {
  const diff = Number(latest.toFixed(1)) - Number(average.toFixed(1));
  if (diff > 0) return "higher";
  if (diff < 0) return "lower";
  return "level";
}

const PulseMetrics = ({ score, days, scoredDays, latest }) => (
  <section className="grid gap-y-7 border-b border-foreground pt-7 pb-8 lg:grid-cols-[1fr_auto] lg:gap-x-9 lg:gap-y-2 lg:pt-11 lg:pb-9">
    <div className="lg:self-end">
      <p className="text-sm font-bold text-accent">Humanity, last {days} days</p>
      <h1 className="mt-1 text-[40px] leading-[1.05] font-bold tracking-[-0.045em] lg:text-[44px]">
        {getVibeLabel(score)}
      </h1>
    </div>

    <div className="numeral mr-0! text-[min(42vw,220px)] lg:row-span-2 lg:self-end">
      {score.toFixed(1)}
      <span className="ml-[0.2em] text-[0.26em] tracking-[-0.02em]">/10</span>
    </div>

    <p className="max-w-[420px] leading-normal text-muted-foreground">
      The average score across {scoredDays} {scoredDays === 1 ? "day" : "days"} of global headlines.{" "}
      {formatDate(latest.date, { month: "long", day: "numeric" })} came in {compare(latest.score, score)}, at{" "}
      {latest.score.toFixed(1)}.
    </p>
  </section>
);

export default PulseMetrics;
