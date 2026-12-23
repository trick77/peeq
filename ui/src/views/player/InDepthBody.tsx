import { seekOnClick } from "../../selection";
import { parseInDepth } from "../../inDepth";

// InDepthBody renders the in-depth text: the lead, then one headed section per
// key point. Shared by the player page and the reading page; without a seek the
// stamps are text, there is no video to move.
export function InDepthBody({
  text,
  seek,
}: {
  text: string;
  seek?: (seconds: number) => void;
}) {
  const doc = parseInDepth(text);
  return (
    <div className="deep">
      {doc.lead.map((p, i) => (
        <p key={i} className="lead">
          {p}
        </p>
      ))}
      {doc.sections.map((s, i) => (
        <section key={i}>
          <h2>
            <span>{s.heading}</span>
            {s.stamp !== null && s.seconds !== null ? (
              seek ? (
                <button
                  type="button"
                  className="ts mono"
                  onClick={seekOnClick(seek, s.seconds)}
                >
                  {s.stamp}
                </button>
              ) : (
                <span className="ts mono">{s.stamp}</span>
              )
            ) : null}
          </h2>
          {s.body.map((p, j) => (
            <p key={j}>{p}</p>
          ))}
        </section>
      ))}
    </div>
  );
}
