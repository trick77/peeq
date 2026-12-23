import type { ReactNode } from "react";
import { Icon, type IconName } from "../../icons";

// Row is one line of Activity, whatever its tense: when, what kind (the icon),
// what it is about, and how it ended or what can be done about it.
export function Row({
  time,
  timeTitle,
  icon,
  iconLabel,
  subject,
  detail,
  end,
  tone,
  indent,
}: {
  time: string;
  timeTitle?: string;
  icon?: IconName;
  iconLabel?: string;
  subject: ReactNode;
  detail?: ReactNode;
  end?: ReactNode;
  /** "ok" is the unremarkable case and gets no colour. */
  tone?: string;
  /** A row that belongs to the fold above it. */
  indent?: boolean;
}) {
  return (
    <li
      className={`act-row${tone ? ` ${tone}` : ""}${indent ? " indent" : ""}`}
    >
      <span className="act-time" title={timeTitle}>
        {time}
      </span>
      <span className="act-ic">
        {icon ? <Icon name={icon} size="18px" label={iconLabel} /> : null}
      </span>
      <div className="act-body">
        {subject}
        {detail ? <div className="act-detail">{detail}</div> : null}
      </div>
      {end ? <div className="act-end">{end}</div> : null}
    </li>
  );
}
