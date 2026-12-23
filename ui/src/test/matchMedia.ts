import { vi } from "vitest";

// stubWidth answers the app's width queries as a window that wide would. Left
// alone, jsdom answers them for its own 1024px.
// Undo with vi.unstubAllGlobals().
export function stubWidth(px: number) {
  vi.stubGlobal("matchMedia", (query: string) => {
    const min = /min-width:\s*(\d+)px/.exec(query);
    const max = /max-width:\s*(\d+)px/.exec(query);
    return {
      matches:
        !!(min || max) &&
        (!min || px >= Number(min[1])) &&
        (!max || px <= Number(max[1])),
      media: query,
      addEventListener() {},
      removeEventListener() {},
    };
  });
}
