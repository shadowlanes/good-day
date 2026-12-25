import React, { useState } from "react";
import { formatDate } from "../lib/dates";

const HEADLINE_PREVIEW = 8;

// Turn references like "(Headlines 2, 3)" or "Headline 5" into linked superscript numbers
function parseRationale(text, headlines) {
  const parts = [];
  const regex = /\s*\(?\bHeadlines?\s+([\d]+(?:\s*,\s*\d+)*)\)?/gi;
  let lastIndex = 0;
  let match;

  while ((match = regex.exec(text)) !== null) {
    parts.push(text.slice(lastIndex, match.index));
    const start = match.index;
    const nums = match[1].split(/\s*,\s*/).map(Number);
    parts.push(
      <sup key={start} className="ml-0.5 text-[0.7em] font-bold text-accent">
        {nums.map((num, i) => {
          const h = headlines[num - 1];
          return (
            <React.Fragment key={num}>
              {i > 0 && ", "}
              {h ? (
                <a href={h.url} target="_blank" rel="noopener noreferrer" title={h.title} className="hover:underline">
                  {num}
                </a>
              ) : (
                num
              )}
            </React.Fragment>
          );
        })}
      </sup>
    );
    lastIndex = match.index + match[0].length;
  }

  parts.push(text.slice(lastIndex));
  return parts;
}

const DayAnalysis = ({ rationale, headlines }) => {
  const [showAll, setShowAll] = useState(false);

  return (
    <>
      <p className="my-7 text-lg leading-normal font-medium tracking-[-0.01em] lg:text-[21px]">
        {parseRationale(rationale, headlines)}
      </p>

      <ol className="grid gap-x-8 lg:grid-cols-2">
        {headlines.map((h, i) => (
          <li key={i} className={i >= HEADLINE_PREVIEW && !showAll ? "hidden lg:block" : ""}>
            <a
              href={h.url}
              target="_blank"
              rel="noopener noreferrer"
              className="group flex h-full gap-3.5 border-t py-3.5"
            >
              <span className="w-[22px] flex-none text-sm leading-normal font-bold text-muted-foreground">{i + 1}</span>
              <span className="min-w-0">
                <span className="block leading-[1.3] font-semibold break-words group-hover:underline">{h.title}</span>
                <span className="mt-1 block text-sm text-muted-foreground">{h.source?.name}</span>
              </span>
            </a>
          </li>
        ))}
      </ol>
      {headlines.length > HEADLINE_PREVIEW && !showAll && (
        <button
          type="button"
          onClick={() => setShowAll(true)}
          className="mt-3 h-13 w-full border border-foreground font-semibold lg:hidden"
        >
          Show all {headlines.length} headlines
        </button>
      )}
    </>
  );
};

// The score and status come with the history; `details` holds the rationale and headlines once loaded
const PulseDetail = ({ pulse, details, failed, onRetry }) => {
  const good = pulse.status === "Good";

  return (
    <article>
      <div className="flex items-end justify-between gap-4">
        <div>
          <h2 className="text-[22px] leading-tight font-bold tracking-[-0.03em]">
            {formatDate(pulse.date, { weekday: "long" })},{" "}
            <span className="inline-block">{formatDate(pulse.date, { month: "long", day: "numeric" })}</span>
          </h2>
          <span
            className={`mt-2.5 inline-block border-[1.5px] px-[7px] py-0.5 text-[13px] leading-tight font-bold ${
              good ? "border-foreground" : "border-accent text-accent"
            }`}
          >
            {good ? "Stable" : "Unstable"}
          </span>
        </div>
        <div className="numeral text-8xl leading-[0.8] lg:text-[84px]">{pulse.score.toFixed(1)}</div>
      </div>

      {details ? (
        <DayAnalysis rationale={details.rationale} headlines={details.headlines} />
      ) : (
        <div role="status" className="my-7 min-h-[60vh] text-lg text-muted-foreground">
          {failed ? (
            <>
              <p>Couldn't load this day's headlines.</p>
              <button
                type="button"
                onClick={onRetry}
                className="mt-4 h-11 border border-foreground px-5 text-[15px] font-semibold text-foreground"
              >
                Try again
              </button>
            </>
          ) : (
            <p>Loading headlines</p>
          )}
        </div>
      )}
    </article>
  );
};

export default PulseDetail;
