import React, { useEffect, useState } from "react";
import PulseCalendar from "./components/PulseCalendar";
import PulseMetrics from "./components/PulseMetrics";
import PulseDetail from "./components/PulseDetail";
import MarketCorrelation from "./components/MarketCorrelation";
import { fetchJson } from "./lib/api";
import { lastDays } from "./lib/dates";
import { useDayDetails } from "./lib/useDayDetails";

const RANGE_OPTIONS = [
  { days: 7, label: "7D", period: "7 days" },
  { days: 30, label: "30D", period: "30 days" },
  { days: 90, label: "90D", period: "90 days" },
  { days: 180, label: "6M", period: "6 months" },
  { days: 365, label: "1Y", period: "year" },
];

const Shell = ({ actions, children }) => (
  <div className="mx-auto max-w-[1240px] px-5 sm:px-8">
    <header className="flex items-center justify-between border-b-4 border-foreground py-5">
      <div className="text-2xl leading-[44px] font-extrabold tracking-[-0.05em]">
        pulse<span className="text-accent">.</span>
      </div>
      {actions}
    </header>
    {children}
  </div>
);

const Message = ({ title, children }) => (
  <main className="py-16">
    <h1 className="text-[40px] leading-[1.05] font-bold tracking-[-0.045em]">{title}</h1>
    {children}
  </main>
);

function App() {
  const [history, setHistory] = useState([]);
  const [selectedDate, setSelectedDate] = useState(null);
  const [error, setError] = useState(null);
  const [rangeDays, setRangeDays] = useState(30);
  // The range the current data belongs to, or null before the first response
  const [loadedDays, setLoadedDays] = useState(null);
  const loading = loadedDays === null;
  const refreshing = loadedDays !== rangeDays;

  useEffect(() => {
    // Ignore a slow response for a range the user has already left
    let stale = false;

    fetchJson(`/api/pulse/history?start=${lastDays(rangeDays).at(-1)}`)
      .then((data) => {
        if (stale) return;
        // Filter out today's data
        const todayStr = new Date().toISOString().split("T")[0];
        setHistory(data.filter((item) => !item.date.startsWith(todayStr)));
        setError(null);
      })
      .catch((err) => {
        if (stale) return;
        console.error("Failed to fetch pulse data from API:", err);
        setError(err.message);
      })
      .finally(() => {
        if (!stale) setLoadedDays(rangeDays);
      });

    return () => {
      stale = true;
    };
  }, [rangeDays]);

  const latest = history[history.length - 1];
  const selected = history.find((h) => h.date === selectedDate) ?? latest;
  const { details, failed, retry } = useDayDetails(selected?.date);

  if (loading) {
    return (
      <Shell>
        <Message title="Loading scores" />
      </Shell>
    );
  }

  if (error) {
    return (
      <Shell>
        <Message title="Couldn't load the scores">
          <p className="mt-3 text-muted-foreground">The Pulse API didn't respond as expected: {error}</p>
          <button
            type="button"
            onClick={() => window.location.reload()}
            className="mt-7 h-12 bg-accent px-6 font-bold text-background"
          >
            Try again
          </button>
        </Message>
      </Shell>
    );
  }

  const { period } = RANGE_OPTIONS.find((option) => option.days === rangeDays);

  const rangePicker = (
    <div role="group" aria-label="Date range" className="flex">
      {RANGE_OPTIONS.map(({ days, label, period }) => (
        <button
          key={days}
          type="button"
          aria-label={`Last ${period}`}
          aria-pressed={rangeDays === days}
          onClick={() => setRangeDays(days)}
          className={`h-11 w-10 text-[13px] font-bold sm:w-11 ${
            rangeDays === days ? "bg-accent text-background" : "hover:bg-card"
          }`}
        >
          {label}
        </button>
      ))}
    </div>
  );

  if (!history.length) {
    return (
      <Shell actions={rangePicker}>
        <Message title="No scores yet">
          <p className="mt-3 text-muted-foreground">
            Nothing was recorded in the last {period}. Try a longer range, or check back after the next daily
            reading at 23:50 UTC.
          </p>
        </Message>
      </Shell>
    );
  }

  const average = history.reduce((acc, p) => acc + p.score, 0) / history.length;

  return (
    <Shell actions={rangePicker}>
      <main aria-busy={refreshing} className={refreshing ? "opacity-60 transition-opacity" : "transition-opacity"}>
        <PulseMetrics score={average} period={period} scoredDays={history.length} latest={latest} />
        <MarketCorrelation history={history} onSelect={setSelectedDate} />

        <div className="grid gap-8 border-t border-foreground pt-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)] lg:gap-10 lg:pt-8">
          <div>
            <PulseCalendar history={history} selectedDate={selected.date} onSelect={setSelectedDate} days={rangeDays} />
          </div>
          <PulseDetail key={selected.date} pulse={selected} details={details} failed={failed} onRetry={retry} />
        </div>
      </main>

      <footer className="mt-14 border-t-4 border-foreground pt-5 pb-8 text-sm text-muted-foreground">
        &copy; {new Date().getFullYear()} Pulse
      </footer>
    </Shell>
  );
}

export default App;
