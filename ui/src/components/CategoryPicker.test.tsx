import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { CategoryPicker } from "./CategoryPicker";
import { CATEGORIES, UNCATEGORIZED } from "../categories";

describe("CategoryPicker", () => {
  it("shows the current category and offers every real one", () => {
    render(<CategoryPicker category="ai" onPick={vi.fn()} />);

    const trigger = screen.getByRole("button", {
      name: /Category: AI/,
    });
    fireEvent.click(trigger);

    const items = screen.getAllByRole("menuitemradio");
    expect(items).toHaveLength(CATEGORIES.length - 1);
    // Uncategorized is a state the app assigns, never one to choose.
    expect(
      items.some((i) => i.textContent?.toLowerCase().includes("uncategorized")),
    ).toBe(false);
    expect(
      items.find((i) => i.textContent === "AI")?.getAttribute("aria-checked"),
    ).toBe("true");
  });

  it("reports the picked category and closes", () => {
    const onPick = vi.fn();
    render(<CategoryPicker category="ai" onPick={onPick} />);

    fireEvent.click(screen.getByRole("button", { name: /Category: AI/ }));
    fireEvent.click(screen.getByRole("menuitemradio", { name: /Gaming/ }));

    expect(onPick).toHaveBeenCalledWith("gaming");
    expect(screen.queryByRole("menu")).toBeNull();
  });

  // The Library card hides an unset category; the Player must not, because it
  // is the only place a no-transcript video can ever get one.
  it("stays visible and pickable when the video is uncategorized", () => {
    const onPick = vi.fn();
    render(<CategoryPicker category={UNCATEGORIZED} onPick={onPick} />);

    const trigger = screen.getByRole("button", { name: /No category/ });
    expect(trigger.textContent).toContain("Uncategorized");

    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitemradio", { name: /Space/ }));
    expect(onPick).toHaveBeenCalledWith("space");
  });

  it("closes on Escape without picking anything", () => {
    const onPick = vi.fn();
    render(<CategoryPicker category="ai" onPick={onPick} />);

    fireEvent.click(screen.getByRole("button", { name: /Category: AI/ }));
    expect(screen.getByRole("menu")).toBeTruthy();

    fireEvent.keyDown(document, { key: "Escape" });

    expect(screen.queryByRole("menu")).toBeNull();
    expect(onPick).not.toHaveBeenCalled();
  });
});
