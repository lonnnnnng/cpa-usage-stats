import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { initializeAppearance } from "../src/lib/host-appearance.ts";

const previousObserver = Object.getOwnPropertyDescriptor(globalThis, "MutationObserver");
afterEach(() => {
  if (previousObserver) Object.defineProperty(globalThis, "MutationObserver", previousObserver);
  else Reflect.deleteProperty(globalThis, "MutationObserver");
});

function fixture() {
  const attrs = new Map<string, string>();
  const hostAttrs = new Map<string, string>();
  let observerCallback = () => {};
  let observed = false;
  let disconnected = false;
  let listener: (() => void) | undefined;
  Object.defineProperty(globalThis, "MutationObserver", {
    configurable: true,
    value: class {
      constructor(callback: () => void) {
        observerCallback = callback;
      }
      observe() {
        observed = true;
      }
      disconnect() {
        disconnected = true;
      }
    },
  });
  const system = {
    matches: false,
    addEventListener: (_: string, callback: () => void) => {
      listener = callback;
    },
    removeEventListener: () => {
      listener = undefined;
    },
  };
  const win = {
    location: { origin: "https://cpa.example" },
    document: {
      documentElement: {
        setAttribute: (name: string, value: string) => attrs.set(name, value),
        toggleAttribute: (name: string, value: boolean) => (value ? attrs.set(name, "") : attrs.delete(name)),
      },
    },
    matchMedia: () => system,
    parent: {} as unknown,
  };
  win.parent = win;
  const parent = {
    location: { origin: "https://cpa.example", hash: "#/plugin-pages/cpa-usage-stats/0" },
    document: { documentElement: { getAttribute: (name: string) => hostAttrs.get(name) ?? null } },
  };
  return {
    win,
    parent,
    attrs,
    hostAttrs,
    system,
    notify: () => observerCallback(),
    systemChange: () => listener?.(),
    observed: () => observed,
    disconnected: () => disconnected,
    listening: () => !!listener,
  };
}

test("standalone follows system changes and removes its listener", () => {
  const f = fixture();
  const dispose = initializeAppearance(f.win as unknown as Window);
  assert.equal(f.attrs.get("data-theme"), "white");
  assert.equal(f.attrs.has("data-cpa-embedded"), false);
  f.system.matches = true;
  f.systemChange();
  assert.equal(f.attrs.get("data-theme"), "dark");
  assert.equal(f.observed(), false);
  dispose();
  assert.equal(f.listening(), false);
});

test("same-origin CPA follows white, warm and dark without local theme storage", () => {
  const f = fixture();
  f.win.parent = f.parent;
  f.system.matches = true;
  const dispose = initializeAppearance(f.win as unknown as Window);
  assert.equal(f.attrs.get("data-theme"), "light");
  assert.equal(f.attrs.has("data-cpa-embedded"), true);
  assert.equal(f.listening(), false);
  for (const theme of ["white", "dark"]) {
    f.hostAttrs.set("data-theme", theme);
    f.notify();
    assert.equal(f.attrs.get("data-theme"), theme);
  }
  f.hostAttrs.delete("data-theme");
  f.notify();
  assert.equal(f.attrs.get("data-theme"), "light");
  dispose();
  assert.equal(f.disconnected(), true);
});

test("unrelated or cross-origin parents cannot set plugin appearance", () => {
  for (const kind of ["unrelated", "cross-origin", "blocked"]) {
    const f = fixture();
    f.win.parent = f.parent;
    f.hostAttrs.set("data-theme", "dark");
    if (kind === "unrelated") f.parent.location.hash = "#/other-page";
    if (kind === "cross-origin") f.parent.location.origin = "https://other.example";
    if (kind === "blocked")
      Object.defineProperty(f.parent, "location", {
        get: () => {
          throw new Error("SecurityError");
        },
      });
    const dispose = initializeAppearance(f.win as unknown as Window);
    assert.equal(f.attrs.get("data-theme"), "white");
    assert.equal(f.attrs.has("data-cpa-embedded"), false);
    assert.equal(f.observed(), false);
    dispose();
  }
});
