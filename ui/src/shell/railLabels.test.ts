import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { readRailLabels, useRailLabels, writeRailLabels } from "./railLabels";

const KEY = "peeq.railLabels";
const own = Object.getOwnPropertyDescriptor(window, "localStorage");

function stub(value: unknown) {
  Object.defineProperty(window, "localStorage", { configurable: true, value });
}

let store: Map<string, string>;
beforeEach(() => {
  store = new Map();
  stub({
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => void store.set(k, v),
  });
});
afterEach(() => {
  if (own) Object.defineProperty(window, "localStorage", own);
  else delete (window as unknown as Record<string, unknown>).localStorage;
});

function blockStorage() {
  const refuse = () => {
    throw new Error("storage blocked");
  };
  stub({ getItem: refuse, setItem: refuse });
}

describe("stored rail labels", () => {
  it("shows the labels unless this browser hid them", () => {
    expect(readRailLabels()).toBe(true);
    store.set(KEY, "nonsense");
    expect(readRailLabels()).toBe(true);
    store.set(KEY, "0");
    expect(readRailLabels()).toBe(false);
  });

  it("writes both states", () => {
    writeRailLabels(false);
    expect(store.get(KEY)).toBe("0");
    writeRailLabels(true);
    expect(store.get(KEY)).toBe("1");
  });

  it("survives a browser that refuses storage", () => {
    blockStorage();
    expect(readRailLabels()).toBe(true);
    expect(() => writeRailLabels(false)).not.toThrow();
  });
});

describe("useRailLabels", () => {
  it("has the stored state in its very first render", () => {
    store.set(KEY, "0");
    const seen: boolean[] = [];
    renderHook(() => seen.push(useRailLabels()[0]));
    expect(seen[0]).toBe(false);
  });

  it("toggles and stores, through one stable function", () => {
    const { result } = renderHook(() => useRailLabels());
    const toggle = result.current[1];
    expect(store.size).toBe(0);

    act(() => toggle());
    expect(result.current[0]).toBe(false);
    expect(store.get(KEY)).toBe("0");

    act(() => toggle());
    expect(result.current[0]).toBe(true);
    expect(store.get(KEY)).toBe("1");
    expect(result.current[1]).toBe(toggle);
  });

  it("still toggles when nothing can be stored", () => {
    blockStorage();
    const { result } = renderHook(() => useRailLabels());
    act(() => result.current[1]());
    expect(result.current[0]).toBe(false);
  });
});
