import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { AutoUnsubscribedSection } from "./AutoUnsubscribedSection";

describe("AutoUnsubscribedSection", () => {
  it("counts the channels beside its title", () => {
    const { container } = render(
      <AutoUnsubscribedSection
        channels={[
          { id: "c1", name: "One", reason: "deleted", at: "2026-07-01" },
          { id: "c2", name: "Two", reason: "deleted", at: "2026-07-02" },
        ]}
        onResubscribe={() => {}}
      />,
    );
    expect(container.querySelector("summary .labelcount")?.textContent).toBe(
      "2",
    );
  });
});
