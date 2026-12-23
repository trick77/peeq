import type { ReactNode } from "react";

// SettingRow is one setting: its name and a sentence of help on the left, the
// control on the right. `wide` is what a setting opens beneath itself (the
// cookie form, a fresh token). `flip` keeps the control beside the name on a
// phone, for controls as small as a switch.
export function SettingRow({
  title,
  help,
  children,
  wide,
  flip,
}: {
  title: string;
  help: ReactNode;
  children?: ReactNode;
  wide?: ReactNode;
  flip?: boolean;
}) {
  return (
    <section className={`setrow${flip ? " flip" : ""}`}>
      <div>
        <h2>{title}</h2>
        <div className="sethelp">{help}</div>
      </div>
      {children ? <div className="setctl">{children}</div> : null}
      {wide ? <div className="setwide">{wide}</div> : null}
    </section>
  );
}

// SwitchRow is a setting that is only on or off. A checkbox underneath, so the
// keyboard and the form semantics are the browser's own.
export function SwitchRow({
  title,
  help,
  checked,
  onChange,
  wide,
}: {
  title: string;
  help: ReactNode;
  checked: boolean;
  onChange: (next: boolean) => void;
  wide?: ReactNode;
}) {
  return (
    <SettingRow title={title} help={help} wide={wide} flip>
      <input
        type="checkbox"
        role="switch"
        className="switch"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
        aria-label={title}
      />
    </SettingRow>
  );
}
