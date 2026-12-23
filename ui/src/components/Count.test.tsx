import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { Count } from "./Count";

describe("Count", () => {
  it("renders the number", () => {
    const { container } = render(<Count n={66} />);
    const el = container.querySelector(".labelcount");
    expect(el?.textContent).toBe("66");
    expect(el).not.toHaveClass("accent");
  });

  it("renders a real 0", () => {
    const { container } = render(<Count n={0} />);
    expect(container.querySelector(".labelcount")?.textContent).toBe("0");
  });

  it("takes the accent tone", () => {
    const { container } = render(<Count n={3} tone="accent" />);
    expect(container.querySelector(".labelcount")).toHaveClass("accent");
  });
});
