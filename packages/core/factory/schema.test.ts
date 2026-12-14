// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseWithFallback } from "../api/schema";
import { EMPTY_FACTORY, FactorySchema, type Factory } from "./schema";

const parse = (raw: unknown) => parseWithFallback<Factory>(raw, FactorySchema, EMPTY_FACTORY, { endpoint: "GET /api/factory" });

describe("FactorySchema", () => {
  it("drops malformed rows and keeps the rest", () => {
    const got = parse({
      agents: [{ id: "a1", name: "Builder", status: "idle" }, { name: "no id" }],
      tasks: [
        { id: "t1", agent_id: "a1", state: "working", since: "2026-01-01T00:00:00Z", issue: { id: "i1", identifier: "FAC-1", number: 1, title: "One", status: "todo" } },
        { id: "t2", agent_id: "a1" },
      ],
      blocked: "nope",
      shipped_7d: "many",
    });
    expect(got.agents.map((a) => a.id)).toEqual(["a1"]);
    expect(got.agents[0]!.avatar_url).toBeNull();
    expect(got.tasks.map((t) => t.id)).toEqual(["t1"]);
    expect(got.blocked).toEqual([]);
    expect(got.shipped_7d).toBe(0);
  });

  it("keeps an unknown task state from a newer server", () => {
    const got = parse({ tasks: [{ id: "t1", agent_id: "a1", state: "paused", since: "", issue: { id: "i1" } }] });
    expect(got.tasks[0]!.state).toBe("paused");
    expect(got.tasks[0]!.issue.identifier).toBe("");
  });

  it("falls back to an empty floor for a non-object body", () => {
    expect(parse(null)).toEqual(EMPTY_FACTORY);
  });
});
