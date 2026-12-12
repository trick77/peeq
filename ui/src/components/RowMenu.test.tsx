import { describe, it, expect, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { RowMenu } from "./RowMenu";

function setup(overrides: Partial<Parameters<typeof RowMenu>[0]> = {}) {
  const onSub = vi.fn();
  const onDelete = vi.fn();
  render(
    <RowMenu
      label="Actions for X"
      actions={[
        { label: "Subscribe", icon: "star", onClick: onSub },
        { label: "Delete", icon: "trash", danger: true, onClick: onDelete },
      ]}
      {...overrides}
    />,
  );
  return { onSub, onDelete };
}

const closed = () =>
  waitFor(() => expect(screen.queryByRole("menuitem")).not.toBeInTheDocument());

describe("RowMenu", () => {
  it("running an action calls its handler and closes the menu", async () => {
    const user = userEvent.setup();
    const { onSub } = setup();
    expect(screen.queryByRole("menuitem")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Actions for X" }));
    await user.click(screen.getByRole("menuitem", { name: "Subscribe" }));
    expect(onSub).toHaveBeenCalledTimes(1);
    await closed();
  });

  it("renders an href action as a link, and closes when it is followed", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    setup({
      actions: [
        {
          label: "Download file",
          icon: "download",
          href: "#file.mp4",
          download: true,
          onClick: onPick,
        },
      ],
    });
    await user.click(screen.getByRole("button", { name: "Actions for X" }));
    const item = screen.getByRole("menuitem", { name: /Download file/ });
    expect(item).toHaveAttribute("href", "#file.mp4");
    await user.click(item);
    expect(onPick).toHaveBeenCalledTimes(1);
    await closed();
  });

  it("Escape closes the menu and returns focus to the trigger", async () => {
    const user = userEvent.setup();
    setup();
    const trigger = screen.getByRole("button", { name: "Actions for X" });
    await user.click(trigger);
    await user.keyboard("{Escape}");
    await closed();
    expect(trigger).toHaveFocus();
  });

  it("an outside click closes the menu", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(screen.getByRole("button", { name: "Actions for X" }));
    await user.click(document.body);
    await closed();
  });

  it("arrow keys move focus between items, wrapping", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(screen.getByRole("button", { name: "Actions for X" }));
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Subscribe" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Delete" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Subscribe" })).toHaveFocus();
  });
});
