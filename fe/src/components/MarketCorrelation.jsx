import React, { useState } from "react";
import { ComposedChart, Bar, Line, Cell, XAxis, YAxis, Tooltip, ResponsiveContainer } from "recharts";
import { isLowScore } from "../lib/colorUtils";
import { formatDate } from "../lib/dates";

// Lines share one colour and are told apart by dash pattern
const ASSETS = [
  { key: "sp500", label: "S&P 500", dash: undefined },
  { key: "gold", label: "Gold", dash: "3 5" },
  { key: "qqq", label: "QQQ", dash: "10 5" },
  { key: "bitcoin", label: "BTC", dash: "10 4 2 4" },
];
const DEFAULT_SELECTED = ["sp500", "gold"];

// Below this many shared days a correlation is noise, so show a dash instead
const MIN_CORRELATION_DAYS = 5;

// Pearson correlation coefficient
function pearson(a, b) {
  const n = a.length;
  const meanA = a.reduce((s, v) => s + v, 0) / n;
  const meanB = b.reduce((s, v) => s + v, 0) / n;
  const num = a.reduce((s, v, i) => s + (v - meanA) * (b[i] - meanB), 0);
  const dA = Math.sqrt(a.reduce((s, v) => s + (v - meanA) ** 2, 0));
  const dB = Math.sqrt(b.reduce((s, v) => s + (v - meanB) ** 2, 0));
  return dA && dB ? num / (dA * dB) : 0;
}

const formatPrice = (value) => "$" + Math.round(value).toLocaleString("en-US");

function formatCorrelation(corr) {
  if (corr == null) return "–";
  const text = Math.abs(corr).toFixed(2);
  if (text === "0.00") return text;
  return (corr > 0 ? "+" : "−") + text;
}

// Price stats over the days that have a price for this asset
function assetStats(history, key) {
  const days = history.filter((h) => h[key] != null);
  if (!days.length) return null;
  const prices = days.map((h) => h[key]);
  const min = Math.min(...prices);
  return {
    min,
    range: Math.max(...prices) - min || 1,
    avg: prices.reduce((s, v) => s + v, 0) / prices.length,
    corr: days.length < MIN_CORRELATION_DAYS ? null : pearson(days.map((h) => h.score), prices),
  };
}

const LineSample = ({ dash }) => (
  <svg aria-hidden="true" width="24" height="4" className="flex-none">
    <path d="M0 2H24" stroke="currentColor" strokeWidth="2.5" strokeDasharray={dash} />
  </svg>
);

// The first label starts at the chart edge instead of centring under its bar, so it isn't cut off
const DateTick = ({ x, y, index, payload }) => (
  <text
    x={index === 0 ? 0 : x}
    y={y}
    dy={16}
    textAnchor={index === 0 ? "start" : "middle"}
    fontSize={13}
    fill="var(--color-muted-foreground)"
  >
    {payload.value}
  </text>
);

const ChartTooltip = ({ active, payload, assets }) => {
  if (!active || !payload?.length) return null;
  const day = payload[0].payload;
  return (
    <div className="min-w-44 border border-foreground bg-background p-3 text-sm">
      <div className="flex items-end justify-between gap-6">
        <span className="text-muted-foreground">{day.label}</span>
        <span className={`text-2xl leading-none font-extrabold tracking-[-0.06em] ${isLowScore(day.score) ? "text-accent" : ""}`}>
          {day.score.toFixed(1)}
        </span>
      </div>
      {assets.map((a) =>
        day[a.key] != null ? (
          <div key={a.key} className="mt-1.5 flex items-center justify-between gap-6">
            <span className="flex items-center gap-2">
              <LineSample dash={a.dash} />
              {a.label}
            </span>
            <span className="font-semibold">{formatPrice(day[a.key])}</span>
          </div>
        ) : null
      )}
    </div>
  );
};

const MarketCorrelation = ({ history, onSelect }) => {
  const [selected, setSelected] = useState(DEFAULT_SELECTED);

  const toggleAsset = (key) =>
    setSelected((prev) => {
      if (!prev.includes(key)) return [...prev, key];
      return prev.length > 1 ? prev.filter((k) => k !== key) : prev;
    });

  const assets = ASSETS.filter((a) => selected.includes(a.key)).map((a) => ({
    ...a,
    stats: assetStats(history, a.key),
  }));

  // Prices are scaled to the 0-10 score range so every line fits the same axis
  const chartData = history.map((day) => {
    const row = { ...day, label: formatDate(day.date, { month: "short", day: "numeric" }) };
    for (const { key, stats } of assets) {
      row[`${key}Norm`] = day[key] != null ? ((day[key] - stats.min) / stats.range) * 10 : null;
    }
    return row;
  });

  const handleChartClick = ({ activeTooltipIndex } = {}) => {
    const day = activeTooltipIndex != null && history[Number(activeTooltipIndex)];
    if (day) onSelect(day.date);
  };

  return (
    <section className="py-8">
      <div className="mb-6 flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="text-[22px] leading-tight font-bold tracking-[-0.03em]">Pulse against the markets</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            Bars are daily scores. <span className="text-accent">Highlighted days fell below 5.</span>
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          {ASSETS.map((a) => {
            const on = selected.includes(a.key);
            return (
              <button
                key={a.key}
                type="button"
                aria-pressed={on}
                onClick={() => toggleAsset(a.key)}
                className={`flex h-11 items-center gap-2 border px-3 text-sm font-semibold ${
                  on ? "border-foreground" : "text-muted-foreground hover:border-muted-foreground"
                }`}
              >
                {on && <LineSample dash={a.dash} />}
                {a.label}
              </button>
            );
          })}
        </div>
      </div>

      <div className="h-[230px] lg:h-[310px]">
        <ResponsiveContainer width="100%" height="100%" initialDimension={{ width: 1, height: 1 }}>
          <ComposedChart
            data={chartData}
            margin={{ top: 4, right: 0, left: 0, bottom: 0 }}
            barCategoryGap="6%"
            onClick={handleChartClick}
            style={{ cursor: "pointer" }}
          >
            <XAxis
              dataKey="label"
              tick={<DateTick />}
              axisLine={{ stroke: "var(--color-foreground)" }}
              tickLine={false}
              interval="equidistantPreserveStart"
              minTickGap={40}
            />
            <YAxis domain={[0, 10]} hide />
            <Tooltip
              content={<ChartTooltip assets={assets} />}
              cursor={{ fill: "var(--color-card)" }}
              isAnimationActive={false}
            />
            <Bar dataKey="score" isAnimationActive={false}>
              {chartData.map((day) => (
                <Cell key={day.date} fill={isLowScore(day.score) ? "var(--color-accent)" : "var(--color-bar)"} />
              ))}
            </Bar>
            {assets.map((a) => (
              <Line
                key={a.key}
                type="linear"
                dataKey={`${a.key}Norm`}
                stroke="var(--color-foreground)"
                strokeWidth={2.5}
                strokeDasharray={a.dash}
                dot={false}
                activeDot={{ r: 4, fill: "var(--color-foreground)", stroke: "var(--color-background)", strokeWidth: 2 }}
                connectNulls
                isAnimationActive={false}
              />
            ))}
          </ComposedChart>
        </ResponsiveContainer>
      </div>

      <dl className="mt-6 grid grid-cols-2 gap-x-6 gap-y-5 sm:flex sm:gap-x-14">
        {assets.map(({ key, label, stats }) => (
          <div key={key}>
            <dt className="text-sm text-muted-foreground">{label} correlation</dt>
            <dd className="text-3xl leading-tight font-extrabold tracking-[-0.05em]">{formatCorrelation(stats?.corr)}</dd>
            <dd className="text-sm text-muted-foreground">
              {stats ? `Average ${formatPrice(stats.avg)}` : "No prices yet"}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  );
};

export default MarketCorrelation;
