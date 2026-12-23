import type { ActivityEvent } from "../../api";
import { parseSqlUTC } from "../../format";

export type Day = { key: string; label: string; events: ActivityEvent[] };

// dayKey is the calendar day in the viewer's zone, so a 01:00 event is not
// filed under the day before for anyone east of Greenwich.
function dayKey(d: Date): string {
  return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`;
}

// groupByDay splits a newest-first log into days, keeping its order.
export function groupByDay(events: ActivityEvent[], now: number): Day[] {
  const today = new Date(now);
  const yesterday = new Date(now);
  // Not now minus 24 hours: on the day the clocks change that is a day off.
  yesterday.setDate(yesterday.getDate() - 1);
  const names: Record<string, string> = {
    [dayKey(today)]: "Today",
    [dayKey(yesterday)]: "Yesterday",
  };
  const days: Day[] = [];
  for (const e of events) {
    const date = parseSqlUTC(e.at);
    const key = dayKey(date);
    const last = days[days.length - 1];
    if (last?.key === key) {
      last.events.push(e);
      continue;
    }
    const label =
      names[key] ??
      date.toLocaleDateString("en-GB", {
        weekday: "long",
        day: "numeric",
        month: "long",
      });
    days.push({ key, label, events: [e] });
  }
  return days;
}
