import { Count } from "./Count";

// TextTabs is the row of plain words that switches what a page shows: the
// Library's filters, Activity's two lists, the Settings groups, the reading
// text under a video. Pressed buttons rather than role="tab": half of these
// rows filter one list instead of swapping panels, and one row must not be
// announced two ways depending on the page.
export type TextTab<T extends string> = {
  id: T;
  label: string;
  /** Omitted while the number is not known: a 0 would claim an empty list. */
  count?: number;
};

export function TextTabs<T extends string>({
  tabs,
  value,
  onChange,
  label,
  className,
}: {
  tabs: TextTab<T>[];
  value: T;
  onChange: (id: T) => void;
  /** Accessible name of the row. */
  label: string;
  className?: string;
}) {
  return (
    <div
      className={`texttabs${className ? ` ${className}` : ""}`}
      role="group"
      aria-label={label}
    >
      {tabs.map((tab) => (
        <button
          key={tab.id}
          type="button"
          aria-pressed={tab.id === value}
          onClick={() => onChange(tab.id)}
        >
          {tab.label}
          {tab.count !== undefined ? (
            <>
              {/* Takes no room in a flex row; keeps the name "All 468". */}{" "}
              <Count n={tab.count} />
            </>
          ) : null}
        </button>
      ))}
    </div>
  );
}
