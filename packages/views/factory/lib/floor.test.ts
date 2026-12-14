// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Factory } from "@multica/core/factory";
import { buildStations, handoffs, holders, minutesSince, plainQuestion } from "./floor";

const issue = (id: string) => ({ id, identifier: "FAC-" + id, number: Number(id), title: "Issue " + id, status: "in_progress" });

const factory: Factory = {
  agents: [
    { id: "a1", name: "Builder", avatar_url: null, status: "idle" },
    { id: "a2", name: "Checker", avatar_url: null, status: "idle" },
    { id: "a3", name: "Shipper", avatar_url: null, status: "idle" },
  ],
  tasks: [
    { id: "t1", agent_id: "a1", state: "waiting", since: "2026-01-01T10:00:00Z", issue: issue("1") },
    { id: "t2", agent_id: "a1", state: "working", since: "2026-01-01T11:00:00Z", issue: issue("2") },
    { id: "t3", agent_id: "a1", state: "waiting", since: "2026-01-01T09:00:00Z", issue: issue("2") },
    { id: "t4", agent_id: "a2", state: "waiting", since: "2026-01-01T12:00:00Z", issue: issue("3") },
  ],
  blocked: [
    { issue: issue("4"), since: "2026-01-01T08:00:00Z", assignee: null, asked_by: { type: "agent", id: "a2" }, question: "Which one?" },
    { issue: issue("5"), since: "2026-01-01T08:00:00Z", assignee: null, asked_by: { type: "member", id: "m1" }, question: "" },
  ],
  shipped_7d: 3,
  generated_at: "",
};

describe("buildStations", () => {
  it("gives each agent its issues once, working first, then blocked, then waiting by age", () => {
    const [builder, checker, shipper] = buildStations(factory);
    expect(builder!.cards.map((c) => c.issue.id)).toEqual(["2", "1"]);
    expect(builder!.mood).toBe("working");
    expect(checker!.cards.map((c) => [c.issue.id, c.state])).toEqual([["4", "blocked"], ["3", "waiting"]]);
    expect(checker!.mood).toBe("blocked");
    expect(shipper!.cards).toEqual([]);
    expect(shipper!.mood).toBe("idle");
  });

  it("leaves a member's question off every station", () => {
    const all = buildStations(factory).flatMap((s) => s.cards.map((c) => c.issue.id));
    expect(all).not.toContain("5");
  });
});

describe("handoffs", () => {
  it("reports issues that moved to another agent, not new or blocked ones", () => {
    const before = holders(buildStations(factory));
    const moved: Factory = { ...factory, tasks: [{ ...factory.tasks[3]!, agent_id: "a3" }, { ...factory.tasks[0]!, issue: issue("9") }] };
    expect(handoffs(before, holders(buildStations(moved)))).toEqual([{ issueId: "3", from: "a2", to: "a3" }]);
  });
});

describe("helpers", () => {
  it("counts whole minutes and never goes negative", () => {
    const now = Date.parse("2026-01-01T12:00:00Z");
    expect(minutesSince("2026-01-01T09:25:30Z", now)).toBe(154);
    expect(minutesSince("2026-01-01T13:00:00Z", now)).toBe(0);
    expect(minutesSince("not a date", now)).toBe(0);
  });

  it("turns a markdown question into one plain line", () => {
    expect(plainQuestion("## Questions\n\n1. **Which** tenant? See [the doc](https://x.test)\n```\ncode\n```\n> quoted")).toBe(
      "Questions 1. Which tenant? See the doc quoted",
    );
  });
});
