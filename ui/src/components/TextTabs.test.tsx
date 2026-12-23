import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { TextTabs } from "./TextTabs";

describe("TextTabs", () => {
  it("shows a count only where the number is known", () => {
    render(
      <TextTabs
        label="Filter"
        value="all"
        onChange={() => {}}
        tabs={[
          { id: "all", label: "All", count: 468 },
          { id: "watched", label: "Watched", count: 0 },
          { id: "favorites", label: "Favorites" },
        ]}
      />,
    );
    const countIn = (name: RegExp) =>
      screen.getByRole("button", { name }).querySelector(".labelcount");
    expect(countIn(/^All/)?.textContent).toBe("468");
    expect(countIn(/^Watched/)?.textContent).toBe("0");
    expect(countIn(/^Favorites/)).toBeNull();
  });
});
