// Pulse dates are midnight UTC, so always format them in UTC to avoid
// showing the previous day in timezones behind it.
export const formatDate = (date, options) =>
  new Date(date).toLocaleDateString("en-US", { timeZone: "UTC", ...options });

export const dayKey = (date) => new Date(date).toISOString().split("T")[0];

// The N calendar days before today, newest first
export function lastDays(count) {
  return Array.from({ length: count }, (_, i) => {
    const d = new Date();
    d.setUTCDate(d.getUTCDate() - (i + 1));
    return dayKey(d);
  });
}
