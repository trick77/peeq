// vitest setupFiles entry (vite.config.ts `test.setupFiles`): jest-dom's matchers on vitest's `expect`. Testing
// Library's cleanup runs by itself between tests (test.globals).
import "@testing-library/jest-dom/vitest";
import { configure } from "@testing-library/react";

// How long findBy*/waitFor wait before they report a hang. Generous, so a
// loaded machine is never the reason a test goes red. Must stay under
// vite.config.ts `test.testTimeout`, or vitest aborts the test before the query
// can report what it saw.
configure({ asyncUtilTimeout: 30_000 });

// jsdom ships no ResizeObserver, which PillStrip constructs on mount. A no-op
// stub is enough: jsdom computes no layout, so the observer would never fire a
// meaningful callback anyway — the component just needs the constructor to
// exist so it can mount.
if (!("ResizeObserver" in globalThis)) {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
}
