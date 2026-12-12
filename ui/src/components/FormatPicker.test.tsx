import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { FormatPicker } from "./FormatPicker";

// The open/close/Escape/outside-click behaviour is CategoryPicker's. What is
// genuinely new here is the DEFAULT badge and the legacy raw-selector value.
describe("FormatPicker", () => {
  function open(name = /Format override/) {
    fireEvent.click(screen.getByRole("button", { name }));
  }

  it("badges the preset the global setting resolves to", () => {
    render(
      <FormatPicker value="" globalPreset="apple-vp9-4k" onPick={vi.fn()} />,
    );
    open();

    // Asserted through the badge's own text, not its class: the badge is the
    // reason this is a menu instead of a <select>, so it has to be readable,
    // and a class name is a styling detail no test should be pinned to.
    const badges = screen.getAllByText("Default");
    expect(badges).toHaveLength(1);
    expect(badges[0].closest("[role=menuitemradio]")?.textContent).toContain(
      "Apple VP9 4K",
    );
  });

  // The global preset can be "custom", which has no row here. Badging nothing
  // is right; badging some other row would be a lie about what gets downloaded.
  it("badges nothing when the global preset is custom or unknown", () => {
    render(<FormatPicker value="" globalPreset="custom" onPick={vi.fn()} />);
    open();

    expect(screen.queryByText("Default")).toBeNull();
  });

  it("checks the stored preset and reports a new pick", () => {
    const onPick = vi.fn();
    render(
      <FormatPicker
        value="apple-1080p"
        globalPreset="best-mp4"
        onPick={onPick}
      />,
    );

    open(/Apple AirPlay 1080p/);
    expect(
      screen
        .getByRole("menuitemradio", { name: /Apple AirPlay 1080p/ })
        .getAttribute("aria-checked"),
    ).toBe("true");

    fireEvent.click(
      screen.getByRole("menuitemradio", { name: /Apple VP9 4K/ }),
    );
    expect(onPick).toHaveBeenCalledWith("apple-vp9-4k");
    expect(screen.queryByRole("menu")).toBeNull();
  });

  // A channel configured before this picker existed holds a hand-typed yt-dlp
  // selector. It must survive being looked at: showing it is what stops the
  // override being silently replaced with something that downloads differently.
  it("shows a legacy raw selector as-is and never picks on its own", () => {
    const onPick = vi.fn();
    render(
      <FormatPicker
        value="bestvideo[height<=1440]+bestaudio"
        globalPreset="apple-1080p"
        onPick={onPick}
      />,
    );

    const trigger = screen.getByRole("button", {
      name: /bestvideo\[height<=1440\]\+bestaudio/,
    });
    expect(trigger.className).toContain("legacy");
    expect(onPick).not.toHaveBeenCalled();

    // No row claims to be the current value, so any pick is a replacement.
    fireEvent.click(trigger);
    expect(
      screen
        .getAllByRole("menuitemradio")
        .some((i) => i.getAttribute("aria-checked") === "true"),
    ).toBe(false);
  });
});
