import React, { useEffect, useState } from "react";
import { isLowScore } from "../lib/colorUtils";
import { dayKey, formatDate, lastDays } from "../lib/dates";

const WEEK = 7;
const LIST_PREVIEW = 14;

function weekTitle(first, last) {
  const start = formatDate(first, { month: "short", day: "numeric" });
  const sameMonth = first.slice(0, 7) === last.slice(0, 7);
  const end = formatDate(last, sameMonth ? { day: "numeric" } : { month: "short", day: "numeric" });
  return `${start} to ${end}`;
}

const ArrowButton = ({ label, path, ...props }) => (
  <button
    type="button"
    aria-label={label}
    className="grid size-11 place-items-center border border-foreground disabled:border-border disabled:text-border"
    {...props}
  >
    <svg aria-hidden="true" width="18" height="18" viewBox="0 0 18 18" fill="none" stroke="currentColor" strokeWidth="2">
      <path d={path} />
    </svg>
  </button>
);

const scoreColor = (day, selected) =>
  day && !selected && isLowScore(day.score) ? "text-accent" : "";

const PulseCalendar = ({ history, selectedDate, onSelect, days }) => {
  const dates = lastDays(days);
  const byDate = Object.fromEntries(history.map((p) => [dayKey(p.date), p]));
  const selectedKey = selectedDate && dayKey(selectedDate);
  const selectedIndex = dates.indexOf(selectedKey);

  const [requestedWeek, setWeek] = useState(0);
  const [showAll, setShowAll] = useState(false);

  // Keep the selected day in view when it changes elsewhere, such as from the chart
  useEffect(() => {
    setWeek(Math.max(0, Math.floor(selectedIndex / WEEK)));
  }, [selectedIndex, days]);

  const lastWeek = Math.ceil(dates.length / WEEK) - 1;
  // A shorter range can leave the requested week out of bounds for one render
  const week = Math.min(requestedWeek, lastWeek);
  const weekDates = dates.slice(week * WEEK, (week + 1) * WEEK).reverse();
  const listCount = showAll ? dates.length : Math.max(LIST_PREVIEW, selectedIndex + 1);

  return (
    <>
      {/* Small screens: one week at a time, with the detail directly below */}
      <div className="lg:hidden">
        <div className="mb-4 flex items-center justify-between">
          <h2 className="text-[22px] font-bold tracking-[-0.03em]">
            {weekTitle(weekDates[0], weekDates[weekDates.length - 1])}
          </h2>
          <div className="flex gap-2">
            <ArrowButton
              label="Previous week"
              path="M11 3L5 9l6 6"
              disabled={week >= lastWeek}
              onClick={() => setWeek(week + 1)}
            />
            <ArrowButton
              label="Next week"
              path="M7 3l6 6-6 6"
              disabled={week === 0}
              onClick={() => setWeek(week - 1)}
            />
          </div>
        </div>
        <div className="grid grid-cols-7 gap-1">
          {weekDates.map((date) => {
            const day = byDate[date];
            const selected = date === selectedKey;
            return (
              <button
                key={date}
                type="button"
                disabled={!day}
                aria-pressed={selected}
                aria-label={`${formatDate(date, { weekday: "long", month: "long", day: "numeric" })}, ${
                  day ? `score ${day.score.toFixed(1)}` : "no data"
                }`}
                onClick={() => onSelect(day.date)}
                className={`flex h-[84px] min-w-0 flex-col items-center justify-between py-2 ${
                  selected ? "bg-foreground text-background" : "bg-card"
                } ${scoreColor(day, selected)}`}
              >
                <span
                  className={`text-[13px] leading-tight font-medium ${selected ? "" : "text-muted-foreground"}`}
                >
                  {formatDate(date, { weekday: "short" })}
                  <br />
                  {formatDate(date, { day: "numeric" })}
                </span>
                <span className="text-[21px] leading-none font-extrabold tracking-[-0.06em]">
                  {day ? day.score.toFixed(1) : "–"}
                </span>
              </button>
            );
          })}
        </div>
      </div>

      {/* Large screens: a list beside the detail */}
      <div className="hidden lg:block">
        <h2 className="text-[22px] font-bold tracking-[-0.03em]">Days</h2>
        <div className="mt-3.5 border-t">
          {dates.slice(0, listCount).map((date) => {
            const day = byDate[date];
            const selected = date === selectedKey;
            return (
              <button
                key={date}
                type="button"
                disabled={!day}
                aria-pressed={selected}
                onClick={() => onSelect(day.date)}
                className={`flex w-full items-center justify-between border-b px-3 py-3.5 text-left ${
                  selected ? "bg-foreground text-background" : "enabled:hover:bg-card"
                }`}
              >
                <span className={day ? "" : "text-muted-foreground"}>
                  <span className="block text-[17px] leading-snug font-semibold">
                    {formatDate(date, { weekday: "long" })}
                  </span>
                  <span className={`block text-sm ${selected ? "" : "text-muted-foreground"}`}>
                    {formatDate(date, { month: "short", day: "numeric" })}
                  </span>
                </span>
                {day ? (
                  <span className={`numeral text-[38px] ${scoreColor(day, selected)}`}>{day.score.toFixed(1)}</span>
                ) : (
                  <span className="text-sm text-muted-foreground">No data</span>
                )}
              </button>
            );
          })}
        </div>
        {(showAll || listCount < dates.length) && dates.length > LIST_PREVIEW && (
          <button
            type="button"
            onClick={() => setShowAll(!showAll)}
            className="mt-4 h-11 border-b-[1.5px] border-foreground text-[15px] font-semibold"
          >
            {showAll ? "Show fewer days" : `Show all ${dates.length} days`}
          </button>
        )}
      </div>
    </>
  );
};

export default PulseCalendar;
