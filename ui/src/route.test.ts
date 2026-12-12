import { describe, it, expect } from "vitest";
import { parsePath, seekFromSearch, toPath } from "./route";

describe("parsePath", () => {
  it("maps id-carrying paths to their view and id", () => {
    expect(parsePath("/video/dQw4w9WgXcQ")).toEqual({
      view: "player",
      videoId: "dQw4w9WgXcQ",
      channelId: null,
      token: null,
    });
    expect(parsePath("/channel/UCabc123").channelId).toBe("UCabc123");
    expect(parsePath("/s/3xK9raPb")).toMatchObject({
      view: "share",
      token: "3xK9raPb",
    });
  });

  // Bookmarks and open tabs from before a page was renamed must not 404;
  // useRoute's mount normalize then rewrites the address bar.
  it("keeps old paths working as soft redirects", () => {
    expect(toPath(parsePath("/queue"))).toBe("/up-next");
    expect(toPath(parsePath("/activity"))).toBe("/history");
    expect(parsePath("/pending").view).toBe("inbox");
    expect(parsePath("/decide").view).toBe("inbox");
  });

  it("falls back to the Library for an unknown path", () => {
    expect(parsePath("/bogus").view).toBe("library");
  });

  // parsePath runs in App's first render with no error boundary, so a mangled
  // external URL must never throw — it keeps the view and the raw id.
  it("tolerates a malformed percent-escape instead of throwing", () => {
    expect(parsePath("/video/100%").videoId).toBe("100%");
    expect(parsePath("/channel/%FF").channelId).toBe("%FF");
  });
});

describe("toPath", () => {
  // The URL never carries state the page is not showing.
  it("encodes only the id relevant to the active view", () => {
    expect(
      toPath({ view: "library", videoId: "v1", channelId: "UCx", token: null }),
    ).toBe("/");
  });

  // Every canonical path survives parse -> build unchanged. This is what makes
  // the mount normalization stable: a valid entry URL is never rewritten.
  it.each([
    "/",
    "/video/v1",
    "/video",
    "/channel/UCx",
    "/channels",
    "/search",
    "/add",
    "/inbox",
    "/up-next",
    "/history",
    "/settings",
    "/s/abc123",
  ])("%s -> parse -> toPath is stable", (path) => {
    expect(toPath(parsePath(path))).toBe(path);
  });
});

// /video/<id>?t=<seconds> is the deep link other tools cite a moment with.
describe("seekFromSearch", () => {
  it.each([
    ["?t=754", 754],
    ["?x=1&t=12", 12],
    ["?t=-5", undefined],
    ["?t=12s", undefined],
    ["", undefined],
  ])("%s -> %s", (search, want) => {
    expect(seekFromSearch(search)).toBe(want);
  });
});
