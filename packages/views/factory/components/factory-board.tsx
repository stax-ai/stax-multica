"use client";

import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import type { FloorCard, Station } from "../lib/floor";
import { bodyColor } from "../lib/mascot";
import { useDuration } from "../lib/use-duration";

const STATE_CLASS: Record<FloorCard["state"], string> = {
  working: "border-success/70",
  waiting: "border-border",
  blocked: "border-warning/70 bg-warning/5",
};

function Card({ card, step, total }: { card: FloorCard; step: number; total: number }) {
  const { t } = useT("factory");
  const p = useWorkspacePaths();
  const since = useDuration();
  const state = card.state === "working" ? t(($) => $.board.working) : card.state === "blocked" ? t(($) => $.card.blocked) : t(($) => $.board.waiting);
  return (
    <li className={cn("flex flex-col gap-1.5 rounded-md border bg-card p-2.5 text-caption", STATE_CLASS[card.state])}>
      <div className="flex items-center justify-between gap-2">
        <AppLink href={p.issueDetail(issueRouteRef(card.issue))} className="font-mono font-medium hover:underline">
          {card.issue.identifier}
        </AppLink>
        <span className="font-mono text-muted-foreground">{since(card.since)}</span>
      </div>
      <p className="line-clamp-2 text-body">{card.issue.title}</p>
      <div className="grid gap-0.5" style={{ gridTemplateColumns: `repeat(${total}, minmax(0, 1fr))` }} aria-hidden="true">
        {Array.from({ length: total }, (_, i) => (
          <i key={i} className={cn("h-1 rounded-full", i < step ? "bg-muted-foreground/50" : i === step ? "bg-brand" : "bg-muted")} />
        ))}
      </div>
      <div className="flex items-center justify-between gap-2 text-muted-foreground">
        <span>{t(($) => $.board.step, { step: step + 1, total })}</span>
        <span className={cn(card.state === "working" && "font-medium text-success", card.state === "blocked" && "font-medium text-warning")}>{state}</span>
      </div>
    </li>
  );
}

/** One column per agent, in line order, with a small card per issue it holds. */
export function FactoryBoard({ stations }: { stations: Station[] }) {
  const { t } = useT("factory");
  const total = stations.length;
  const count = stations.reduce((n, s) => n + s.cards.length, 0);
  return (
    <section aria-labelledby="factory-board" className="flex min-w-0 flex-col gap-3">
      <header className="flex items-baseline gap-2">
        <h2 id="factory-board" className="text-body font-medium">{t(($) => $.board.title)}</h2>
        <span className="text-caption text-muted-foreground">{t(($) => $.board.count, { count })}</span>
      </header>
      <div className="grid auto-cols-[minmax(13rem,1fr)] grid-flow-col gap-3 overflow-x-auto pb-2">
        {stations.map((s) => (
          <div key={s.agent.id} className="flex min-w-0 flex-col rounded-md bg-muted/40" style={{ borderTop: `3px solid ${bodyColor(s.index)}` }}>
            <div className="flex items-center gap-2 px-2.5 pt-2 pb-1.5 text-body font-medium">
              <span className="truncate">{s.agent.name}</span>
              <span className="ml-auto font-mono text-caption text-muted-foreground">{s.cards.length}</span>
            </div>
            <ul className="flex flex-col gap-2 px-2 pb-2">
              {s.cards.map((card) => <Card key={card.key} card={card} step={s.index} total={total} />)}
              {!s.cards.length && <li className="px-1 text-caption text-muted-foreground italic">{t(($) => $.board.empty)}</li>}
            </ul>
          </div>
        ))}
      </div>
    </section>
  );
}
