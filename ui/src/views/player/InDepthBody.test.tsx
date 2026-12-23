import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { InDepthBody } from "./InDepthBody";

const TEXT =
  "Does it work? Yes, at 45 °C.\n\n### Flow temperature decides it [4:12]\n\nEvery degree counts.";

describe("InDepthBody", () => {
  it("renders the lead and headed sections, and seeks to a stamp", async () => {
    const seek = vi.fn();
    render(<InDepthBody text={TEXT} seek={seek} />);
    expect(
      screen.getByText("Does it work? Yes, at 45 °C."),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { name: /Flow temperature decides it/ }),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "4:12" }));
    expect(seek).toHaveBeenCalledWith(252);
  });

  // No video to move: the stamp is text, not a button that does nothing.
  it("renders stamps as text without a seek", () => {
    render(<InDepthBody text={TEXT} />);
    expect(screen.getByText("4:12").tagName).toBe("SPAN");
    expect(screen.queryByRole("button")).toBeNull();
  });
});
