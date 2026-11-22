import { describe, expect, it } from "vitest";

import { loadProfile } from "./profile.js";

describe("loadProfile", () => {
  it("gives up when the request outlives its signal", async () => {
    const signal = AbortSignal.timeout(5);
    await expect(loadProfile("u1", { signal })).rejects.toThrow();
  });
});
