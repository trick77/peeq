import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { SignIn } from "./SignIn";

describe("SignIn", () => {
  it("offers exactly one action, pointing at the login endpoint", () => {
    render(<SignIn />);
    const go = screen.getByRole("link", { name: "Sign in" });
    expect(go).toHaveAttribute("href", "/api/auth/login");
  });

  it("spins instead of offering a button while the session check is in flight", () => {
    render(<SignIn checking />);
    expect(screen.queryByRole("link", { name: "Sign in" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent(
      "Checking your session",
    );
  });

  it("says sign-in did not complete after a failed callback", () => {
    render(<SignIn failed />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Sign-in didn't complete",
    );
  });

  // A failed callback followed by an unreachable /api/auth/me is reachable.
  // Two alerts would contradict each other; unreachable is the more
  // fundamental fact and wins.
  it("shows only the unreachable message when both are set", () => {
    render(<SignIn unreachable failed />);
    const alerts = screen.getAllByRole("alert");
    expect(alerts).toHaveLength(1);
    expect(alerts[0]).toHaveTextContent("Couldn't reach the server");
  });

  it("says why it is here after a session expired mid-use", () => {
    render(<SignIn expired />);
    expect(screen.getByRole("alert")).toHaveTextContent(/session expired/i);
    expect(screen.getByRole("link", { name: "Sign in" })).toBeInTheDocument();
  });
});
