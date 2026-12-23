import type { ReactNode } from "react";
import type { Job, SummaryJob } from "../../api/types";
import { ThumbFill } from "../../components/ThumbFill";
import {
  etaLabel,
  summaryPhaseInfo,
  SUMMARY_PHASE_COUNT,
  videoLabel,
} from "../../format";
import { useJobProgress } from "../../shell/progressStore";
import { Button } from "../../ui";
import { VideoIdLink, VideoSubject } from "./VideoSubject";

function Card({
  videoId,
  title,
  percent,
  status,
  failed,
  action,
  onOpenVideo,
}: {
  videoId: string;
  title?: string;
  percent: number;
  status: ReactNode;
  failed?: boolean;
  action?: ReactNode;
  onOpenVideo?: (id: string) => void;
}) {
  const label = videoLabel(title);
  return (
    <div className={`livecard${failed ? " fail" : ""}`}>
      <div className="thumb">
        <ThumbFill id={videoId} hasThumbnail />
      </div>
      <div className="livecard-body">
        <VideoSubject id={videoId} label={label} onOpenVideo={onOpenVideo} />
        <div className="livetrack">
          <i style={{ width: `${percent}%` }} />
        </div>
        <p className="act-detail">
          {status}
          {label.placeholder ? <VideoIdLink id={videoId} /> : null}
        </p>
      </div>
      {action}
    </div>
  );
}

// LiveDownload follows its own job in the progress store, so a tick re-renders
// this card and nothing else on the page (see progressStore).
export function LiveDownload({
  job,
  onCancel,
  onOpenVideo,
}: {
  job: Job;
  onCancel: (jobId: number) => void;
  onOpenVideo?: (id: string) => void;
}) {
  const progress = useJobProgress(job.job_id);
  const eta = progress ? etaLabel(progress.eta) : "";
  const status = progress
    ? `Downloading ${Math.round(progress.percent)}%${eta ? `, ${eta}` : ""}`
    : job.title
      ? "Contacting YouTube"
      : "Starting the download";
  return (
    <Card
      videoId={job.video_id}
      title={job.title}
      percent={progress?.percent ?? 0}
      status={status}
      onOpenVideo={onOpenVideo}
      action={
        <Button
          type="button"
          variant="secondary"
          onClick={() => onCancel(job.job_id)}
        >
          Cancel
        </Button>
      }
    />
  );
}

// phaseStatus words a running summary's live phase. The run's last frame can
// land while the job is still listed as running, and its phase is then the
// run's outcome (useLiveQueue): "done" keeps the bar full instead of snapping
// back to step 1, and "error" says failed, not "gave up", because most errors
// get another attempt.
function phaseStatus(phase: string | undefined): {
  text: string;
  percent: number;
  failed?: boolean;
} {
  if (phase === "" || phase === "done") return { text: "Done", percent: 100 };
  if (phase === "error") return { text: "Failed", percent: 0, failed: true };
  if (phase === "no_transcript") {
    return { text: "No transcript", percent: 0 };
  }
  const { label, step } = summaryPhaseInfo(phase);
  return {
    text: `${label}, step ${step} of ${SUMMARY_PHASE_COUNT}`,
    percent: (step / SUMMARY_PHASE_COUNT) * 100,
  };
}

// LiveSummary has no Cancel: summaries run unattended.
export function LiveSummary({
  job,
  phase,
  onOpenVideo,
}: {
  job: SummaryJob;
  phase?: string;
  onOpenVideo?: (id: string) => void;
}) {
  const { text, percent, failed } = phaseStatus(phase);
  return (
    <Card
      videoId={job.video_id}
      title={job.title}
      percent={percent}
      status={text}
      failed={failed}
      onOpenVideo={onOpenVideo}
    />
  );
}
