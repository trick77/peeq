import { useState } from "react";
import type { UpcomingItem } from "../../api";
import { Button } from "../../ui";
import { clockOf, kindOf, plannedWhen, subjectNode } from "../agenda";
import { Row } from "./Row";
import { canSkip, rowKey, type SkipState } from "./useSchedule";

// Plurals of the two kinds peeq schedules. An unknown kind keeps its own word.
const PLURAL: Record<string, string> = {
  scan: "channel scans",
  channel_meta: "metadata refreshes",
};

// ScheduleFold is all timed work of one kind on one line: with a few dozen
// channels the schedule is otherwise the whole page. A single item needs no
// fold, and `open` (a search) shows the items the search was for.
export function ScheduleFold({
  items,
  now,
  open,
  skipped,
  onSkip,
  onUndo,
  onOpenChannel,
}: {
  items: UpcomingItem[];
  now: number;
  open: boolean;
  skipped: Record<string, SkipState>;
  onSkip: (item: UpcomingItem) => void;
  onUndo: (item: UpcomingItem, previousAt: string) => void;
  onOpenChannel?: (id: string) => void;
}) {
  const [shown, setShown] = useState(false);
  const first = items[0];
  const kind = kindOf(first.kind);
  const folds = items.length > 1 && !open;

  return (
    <>
      {folds ? (
        <Row
          time={clockOf(first.at as string)}
          icon={kind.icon}
          iconLabel={kind.label}
          subject={
            <div className="act-subject">
              {`${items.length} ${PLURAL[first.kind] ?? kind.label}, ${first.subject || kind.label} first`}
            </div>
          }
          end={
            <Button
              type="button"
              variant="ghost"
              small
              aria-expanded={shown}
              aria-label={`${shown ? "Hide" : "Show"} the ${PLURAL[first.kind] ?? kind.label}`}
              onClick={() => setShown((v) => !v)}
            >
              {shown ? "Hide" : "Show"}
            </Button>
          }
        />
      ) : null}
      {!folds || shown
        ? items.map((item) => {
            const key = rowKey(item);
            const state = skipped[key];
            // Until the call returns there is nothing to restore, so no Undo.
            const isSkipped = Boolean(state && state.previousAt);
            const name = item.subject || kind.label;
            const deed = item.summary || kind.label;
            return (
              <Row
                key={key}
                time={clockOf(item.at as string)}
                icon={folds ? undefined : kind.icon}
                iconLabel={kind.label}
                indent={folds}
                tone={isSkipped ? "skipped" : undefined}
                subject={
                  <div className="act-subject">
                    {subjectNode(
                      item.kind,
                      item.subject_id,
                      name,
                      onOpenChannel,
                    )}
                  </div>
                }
                detail={folds ? undefined : deed}
                end={
                  <>
                    <span>
                      {isSkipped ? "Skipped" : plannedWhen(item.at, now)}
                    </span>
                    {!canSkip(item) ? null : isSkipped ? (
                      <Button
                        type="button"
                        variant="ghost"
                        small
                        disabled={state.busy}
                        onClick={() => onUndo(item, state.previousAt)}
                      >
                        Undo
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        variant="ghost"
                        small
                        disabled={state?.busy}
                        onClick={() => onSkip(item)}
                        aria-label={`Skip ${deed} for ${name}`}
                      >
                        Skip
                      </Button>
                    )}
                  </>
                }
              />
            );
          })
        : null}
    </>
  );
}
