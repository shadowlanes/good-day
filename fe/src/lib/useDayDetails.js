import { useEffect, useState } from "react";
import { fetchJson } from "./api";

/**
 * The rationale and headlines for one day. The last 7 days are loaded up front;
 * older days are loaded when first opened. Loaded days are kept until the page closes.
 */
export function useDayDetails(date) {
  const [days, setDays] = useState({});
  const [recentSettled, setRecentSettled] = useState(false);
  const [failedDate, setFailedDate] = useState(null);

  useEffect(() => {
    fetchJson("/api/pulse/last-7-days?days=7")
      .then((recent) => setDays((prev) => ({ ...prev, ...Object.fromEntries(recent.map((d) => [d.date, d])) })))
      // Not fatal: the days are then loaded one at a time, like older ones
      .catch((err) => console.error("Failed to load the last 7 days:", err))
      .finally(() => setRecentSettled(true));
  }, []);

  const failed = date != null && failedDate === date;
  const needed = recentSettled && date != null && !days[date] && !failed;

  useEffect(() => {
    if (!needed) return;
    let stale = false;

    fetchJson(`/api/pulse/details/${encodeURIComponent(date)}`)
      // Keep the day even if the user has moved on, in case they come back
      .then((day) => setDays((prev) => ({ ...prev, [date]: day })))
      .catch((err) => {
        console.error(`Failed to load ${date}:`, err);
        if (!stale) setFailedDate(date);
      });

    return () => {
      stale = true;
    };
  }, [date, needed]);

  return { details: days[date], failed, retry: () => setFailedDate(null) };
}
