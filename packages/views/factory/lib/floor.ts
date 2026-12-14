import type { Factory, FactoryAgent, FactoryBlocked, FactoryTask } from "@multica/core/factory";

// Pure shaping of GET /api/factory for the floor, the board and the hand-off
// animation.

export type CardState = "working" | "waiting" | "blocked";

export interface FloorCard {
  key: string;
  agentId: string;
  issue: FactoryTask["issue"];
  state: CardState;
  since: string;
}

export interface Station {
  agent: FactoryAgent;
  index: number;
  cards: FloorCard[];
  /** working beats blocked beats waiting; idle when nothing is on the desk. */
  mood: CardState | "idle";
}

const RANK: Record<CardState, number> = { working: 0, blocked: 1, waiting: 2 };

/** One station per agent, in the server's order, with the issues it holds. */
export function buildStations(factory: Factory): Station[] {
  const byAgent = new Map<string, FloorCard[]>();
  const push = (card: FloorCard) => {
    const list = byAgent.get(card.agentId) ?? [];
    if (!list.some((c) => c.issue.id === card.issue.id)) list.push(card);
    byAgent.set(card.agentId, list);
  };
  for (const task of factory.tasks) {
    push({ key: task.id, agentId: task.agent_id, issue: task.issue, state: task.state === "working" ? "working" : "waiting", since: task.since });
  }
  for (const b of factory.blocked) {
    const agentId = askingAgent(b);
    if (agentId) push({ key: "blocked:" + b.issue.id, agentId, issue: b.issue, state: "blocked", since: b.since });
  }
  return factory.agents.map((agent, index) => {
    const cards = (byAgent.get(agent.id) ?? []).sort(
      (a, b) => RANK[a.state] - RANK[b.state] || Date.parse(a.since) - Date.parse(b.since),
    );
    return { agent, index, cards, mood: cards[0]?.state ?? "idle" };
  });
}

/** The agent that left the question on a blocked issue, if an agent did. */
export function askingAgent(b: FactoryBlocked): string | null {
  return b.asked_by?.type === "agent" ? b.asked_by.id : null;
}

/** Issue id → agent id for every issue on the line. */
export function holders(stations: Station[]): Map<string, string> {
  const out = new Map<string, string>();
  for (const s of stations) for (const c of s.cards) if (c.state !== "blocked") out.set(c.issue.id, s.agent.id);
  return out;
}

/** Issues that moved from one agent to another between two readings. */
export function handoffs(before: Map<string, string>, after: Map<string, string>): { issueId: string; from: string; to: string }[] {
  const out: { issueId: string; from: string; to: string }[] = [];
  for (const [issueId, to] of after) {
    const from = before.get(issueId);
    if (from && from !== to) out.push({ issueId, from, to });
  }
  return out;
}

/** Whole minutes from `iso` to `now`, never negative. */
export function minutesSince(iso: string, now: number): number {
  const t = Date.parse(iso);
  return Number.isNaN(t) ? 0 : Math.max(0, Math.floor((now - t) / 60000));
}

/** A blocked issue's question as plain text: no code fences, no markdown marks, one paragraph run. */
export function plainQuestion(markdown: string): string {
  return markdown
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/!\[[^\]]*\]\([^)]*\)/g, "")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/^#+\s*/gm, "")
    .replace(/[*_`>]/g, "")
    .replace(/\s+/g, " ")
    .trim();
}
