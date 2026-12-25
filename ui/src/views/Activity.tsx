import { useCallback, useMemo, useState, type ReactNode } from "react";
import type { ActivityEvent, UpcomingItem } from "../api";
import type { Job, SummaryJob } from "../api/types";
import { SearchField } from "../components/SearchField";
import { TextTabs } from "../components/TextTabs";
import { videoLabel } from "../format";
import { useNow } from "../hooks/useNow";
import { Button, Spinner } from "../ui";
import { groupByDay } from "./activity/days";
import { LiveDownload, LiveSummary } from "./activity/LiveCard";
import { Row } from "./activity/Row";
import { ScheduleFold } from "./activity/ScheduleFold";
import { PAGE_SIZE, useActivityLog } from "./activity/useActivityLog";
import { useSchedule } from "./activity/useSchedule";
import { VideoIdLink, VideoSubject } from "./activity/VideoSubject";
import { clockOf, kindOf, leadCap, subjectNode } from "./agenda";

// Activity is everything peeq does, on one line of time: what runs now, what
// comes next, and what already happened, newest first.
//
// The lanes come from App (jobs, summaries and their live progress), which owns
// every SSE stream. Downloads run one at a time so YouTube does not block us,
// summaries on their own worker, so one of each can run at the same moment.

type Tab = "all" | "problems";

// What a kind did, for an event whose own summary is missing.
const PAST: Record<string, string> = {
  scan: "Scanned",
  channel_meta: "Metadata refreshed",
  download: "Downloaded",
  summary: "Summarized",
  retention: "Cleaned up",
  ytdlp: "Maintenance",
  access: "Access",
};

// Each stall has its own way out, and only the kill switch has a Resume button
// to point at.
const STALLED = {
  youtube:
    "Nothing is running because Peeq is paused. Resume it above and queued work starts again.",
  disk: "Nothing is running because the disk is full. Free up space and downloads start again.",
  cookie:
    "Nothing is running because YouTube needs a fresh cookie. Replace it in Settings and downloads start again.",
};

function isProblem(e: ActivityEvent): boolean {
  return e.outcome === "fail" || e.outcome === "warn";
}

function matches(q: string, ...fields: (string | undefined)[]): boolean {
  if (!q) return true;
  const needle = q.toLowerCase();
  return fields.some((f) => (f ?? "").toLowerCase().includes(needle));
}

function groupByKind(items: UpcomingItem[], q: string): UpcomingItem[][] {
  const byKind = new Map<string, UpcomingItem[]>();
  for (const item of items) {
    const kind = kindOf(item.kind).label;
    if (!matches(q, item.subject, item.summary, kind)) continue;
    const list = byKind.get(item.kind);
    if (list) list.push(item);
    else byKind.set(item.kind, [item]);
  }
  return [...byKind.values()];
}

export function Activity({
  jobs,
  summaries,
  summaryPhaseByVideoId,
  live,
  search = "",
  onSearchChange,
  onCancel,
  onOpenChannel,
  onOpenVideo,
  stalled,
}: {
  jobs: Job[];
  summaries: SummaryJob[];
  summaryPhaseByVideoId?: Record<string, string>;
  /** Newest events pushed over SSE, collected by App. */
  live: ActivityEvent[];
  /** Owned by App, so a search survives leaving the page. */
  search?: string;
  onSearchChange?: (value: string) => void;
  onCancel: (jobId: number) => Promise<void>;
  onOpenChannel?: (id: string) => void;
  onOpenVideo?: (id: string) => void;
  /** Why YouTube work is stopped, if it is. */
  stalled?: keyof typeof STALLED;
}) {
  const [tab, setTab] = useState<Tab>("all");
  const q = search.trim();
  const now = useNow(60_000);

  const laneSignature = useMemo(
    () =>
      [
        ...jobs.map((j) => `d${j.job_id}:${j.state}`),
        ...summaries.map((s) => `s${s.id}:${s.state}`),
      ].join(","),
    [jobs, summaries],
  );
  const schedule = useSchedule(laneSignature, now);
  const log = useActivityLog(live, search);

  const [cancelError, setCancelError] = useState<string | null>(null);
  const cancelJob = useCallback(
    (jobId: number) => {
      setCancelError(null);
      onCancel(jobId).catch((e: unknown) => {
        setCancelError(
          `Couldn’t cancel that download. ${(e as Error).message ?? ""}`.trim(),
        );
      });
    },
    [onCancel],
  );

  const jobMatches = (j: Job | SummaryJob) =>
    matches(q, j.title, j.video_id, j.channel_name);
  // A finished or failed download is not upcoming work: it is in the log.
  const running = jobs.filter((j) => j.state === "running").filter(jobMatches);
  const waiting = jobs.filter((j) => j.state === "pending").filter(jobMatches);
  const reading = summaries
    .filter((s) => s.state === "running")
    .filter(jobMatches);
  const unread = summaries
    .filter((s) => s.state !== "running")
    .filter(jobMatches);
  const gaveUp = schedule.gaveUp.filter(jobMatches);
  const scheduled = groupByKind(schedule.items, q);

  const problems = log.events.filter(isProblem);
  const all = tab === "all";
  const days = groupByDay(all ? log.events : problems, now);

  const hasNow = running.length + reading.length > 0;
  const hasNext = waiting.length + unread.length + scheduled.length > 0;

  // What stands in for Now and Next when both are empty. A search that emptied
  // them is answered at the bottom, together with the log.
  let idle: ReactNode = null;
  if (all && !hasNow && !hasNext && !q) {
    if (stalled) idle = STALLED[stalled];
    else if (schedule.loaded && !schedule.failed) {
      idle =
        "Nothing scheduled yet. Subscribe to a channel and Peeq will start checking it for you.";
    }
  }

  const error = schedule.skipError ?? cancelError;
  const nothingMatches =
    q !== "" &&
    log.loaded &&
    days.length === 0 &&
    gaveUp.length === 0 &&
    !(all && (hasNow || hasNext));

  return (
    <div className="activity">
      <div className="toolrow">
        <TextTabs<Tab>
          label="Show"
          value={tab}
          onChange={setTab}
          tabs={[
            { id: "all", label: "Everything" },
            {
              id: "problems",
              label: "Problems",
              // Counts the rows held, so it waits for them.
              count: log.loaded ? problems.length + gaveUp.length : undefined,
            },
          ]}
        />
        <SearchField
          value={search}
          onChange={(v) => onSearchChange?.(v)}
          placeholder="Search activity"
          label="Search activity"
          maxWidth={260}
        />
      </div>

      {/* Above the lists, not on the row it belongs to: that row has often gone
          by the time the call comes back. */}
      {error ? (
        <div className="errline" role="status">
          {error}
        </div>
      ) : null}

      {idle ? <p className="act-note">{idle}</p> : null}

      {all && hasNow ? (
        <section>
          <h2>Now</h2>
          {running.map((job) => (
            <LiveDownload
              key={job.job_id}
              job={job}
              onCancel={cancelJob}
              onOpenVideo={onOpenVideo}
            />
          ))}
          {reading.map((job) => (
            <LiveSummary
              key={job.id}
              job={job}
              phase={summaryPhaseByVideoId?.[job.video_id]}
              onOpenVideo={onOpenVideo}
            />
          ))}
        </section>
      ) : null}

      {all && (hasNext || schedule.failed) ? (
        <section>
          <h2>Next</h2>
          <ul>
            {waiting.map((job) => {
              // With YouTube work stopped nobody is reading details, so the
              // placeholder must not say so.
              const label = videoLabel(
                job.title,
                stalled ? "stalled" : "fetching",
              );
              return (
                <Row
                  key={`d${job.job_id}`}
                  time="queued"
                  icon="download"
                  iconLabel="Download"
                  subject={
                    <VideoSubject
                      id={job.video_id}
                      label={label}
                      onOpenVideo={onOpenVideo}
                    />
                  }
                  detail={
                    label.placeholder ? (
                      <>
                        Download
                        <VideoIdLink id={job.video_id} />
                      </>
                    ) : (
                      job.channel_name
                    )
                  }
                  end={
                    <Button
                      type="button"
                      variant="ghost"
                      small
                      onClick={() => cancelJob(job.job_id)}
                    >
                      Cancel
                    </Button>
                  }
                />
              );
            })}
            {unread.map((job) => (
              <Row
                key={`s${job.id}`}
                time="queued"
                icon="alignLeft"
                iconLabel="Summary"
                subject={
                  <VideoSubject
                    id={job.video_id}
                    label={videoLabel(job.title)}
                    onOpenVideo={onOpenVideo}
                  />
                }
                detail={job.channel_name}
              />
            ))}
            {scheduled.map((items) => (
              <ScheduleFold
                key={items[0].kind}
                items={items}
                now={now}
                open={q !== ""}
                skipped={schedule.skipped}
                onSkip={schedule.skip}
                onUndo={schedule.undo}
                onOpenChannel={onOpenChannel}
              />
            ))}
          </ul>
          {schedule.failed ? (
            <div className="errline">Couldn’t load the schedule.</div>
          ) : null}
          {/* The server's count spans every kind, so it is only true of the
              unfiltered list. */}
          {schedule.truncated > 0 && !q ? (
            <p className="act-note">{schedule.truncated} more scheduled.</p>
          ) : null}
        </section>
      ) : null}

      {/* These jobs show nowhere else: they left the queue, and one that failed
          after the summary step left its video reading "done". last_error is
          the only record of which limit it hit. */}
      {gaveUp.length > 0 ? (
        <section>
          <h2>
            Gave up
            <Button
              type="button"
              variant="secondary"
              small
              onClick={schedule.retryAll}
              busy={schedule.retrying}
            >
              Retry all
            </Button>
          </h2>
          <ul>
            {gaveUp.map((job) => (
              <Row
                key={job.id}
                time=""
                icon="warning"
                iconLabel="Summary"
                tone="fail"
                subject={
                  <VideoSubject
                    id={job.video_id}
                    label={videoLabel(job.title, "failed")}
                    onOpenVideo={onOpenVideo}
                  />
                }
                detail={job.last_error}
                end="Summary gave up"
              />
            ))}
          </ul>
        </section>
      ) : null}

      {days.map((day) => (
        <section key={day.key}>
          <h2>{day.label}</h2>
          <ul>
            {day.events.map((e) => {
              const kind = kindOf(e.kind);
              return (
                <Row
                  key={e.id}
                  time={clockOf(e.at)}
                  timeTitle={e.at}
                  icon={isProblem(e) ? "warning" : kind.icon}
                  iconLabel={kind.label}
                  tone={isProblem(e) ? e.outcome : undefined}
                  subject={
                    <div className="act-subject">
                      {subjectNode(
                        e.kind,
                        e.subject_id,
                        e.subject || kind.label,
                        onOpenChannel,
                        onOpenVideo,
                      )}
                    </div>
                  }
                  detail={e.detail}
                  end={
                    leadCap(e.summary?.trim() ?? "") ||
                    (PAST[e.kind] ?? kind.label)
                  }
                />
              );
            })}
          </ul>
        </section>
      ))}

      {log.error ? (
        <div className="errline">{log.error}</div>
      ) : !log.loaded ? (
        <p className="loadline">
          <Spinner size="15px" /> Loading
        </p>
      ) : nothingMatches ? (
        <p className="act-note">{`Nothing matches “${q}”.`}</p>
      ) : days.length === 0 && !q ? (
        all ? (
          <p className="act-note">
            The log fills in as Peeq scans channels, downloads videos and tidies
            up.
          </p>
        ) : gaveUp.length === 0 ? (
          <p className="act-note">
            {log.hasMore
              ? `No problems in the last ${log.events.length} entries.`
              : "No problems."}
          </p>
        ) : null
      ) : null}

      {/* Shown under Problems too, even with none on screen: the older ones are
          only on the pages not loaded yet. */}
      {log.loaded && log.hasMore ? (
        <div className="act-more">
          <Button
            type="button"
            variant="secondary"
            small
            onClick={log.loadMore}
            busy={log.loadingMore}
          >
            Load {PAGE_SIZE} more
          </Button>
          {log.moreError ? (
            <span className="setbad">{log.moreError}</span>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
