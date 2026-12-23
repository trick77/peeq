// Count is the one number shown beside a label: tabs, chips, the rail, a
// section title. A 0 is a real answer and is rendered; while the number is not
// known the caller leaves the Count out.
export function Count({ n, tone }: { n: number; tone?: "accent" }) {
  return <span className={`labelcount${tone ? ` ${tone}` : ""}`}>{n}</span>;
}
