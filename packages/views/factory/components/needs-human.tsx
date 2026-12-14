"use client";

import { useActorName } from "@multica/core/workspace/hooks";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import type { FactoryBlocked } from "@multica/core/factory";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { plainQuestion } from "../lib/floor";
import { useDuration } from "../lib/use-duration";

/** Blocked issues, each with the question it stopped on. Answering happens on the issue. */
export function NeedsHuman({ items }: { items: FactoryBlocked[] }) {
  const { t } = useT("factory");
  const p = useWorkspacePaths();
  const { getActorName } = useActorName();
  const since = useDuration();
  return (
    <section aria-labelledby="factory-needs" className="flex flex-col gap-3">
      <header className="flex items-baseline gap-2">
        <h2 id="factory-needs" className="text-body font-medium">{t(($) => $.needs.title)}</h2>
        <span className="text-caption text-muted-foreground">
          {items.length ? t(($) => $.needs.count, { count: items.length }) : t(($) => $.needs.none)}
        </span>
      </header>
      {items.length > 0 && (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(18rem,1fr))] gap-3">
          {items.map((b) => {
            const question = plainQuestion(b.question);
            const asker = b.asked_by ? getActorName(b.asked_by.type, b.asked_by.id) : "";
            return (
              <li key={b.issue.id} className="flex flex-col gap-2 rounded-md border border-warning/60 bg-warning/5 p-3">
                <div className="flex items-center justify-between gap-2 text-caption">
                  <span className="truncate font-medium">{asker ? t(($) => $.needs.asks, { name: asker }) : null}</span>
                  <span className="shrink-0 font-mono text-warning">{t(($) => $.needs.waiting, { duration: since(b.since) })}</span>
                </div>
                <AppLink href={p.issueDetail(issueRouteRef(b.issue))} className="flex min-w-0 gap-2 text-body hover:underline">
                  <span className="shrink-0 font-mono text-muted-foreground">{b.issue.identifier}</span>
                  <span className="truncate">{b.issue.title}</span>
                </AppLink>
                <p className="line-clamp-6 text-body text-foreground/90">{question || t(($) => $.needs.no_question)}</p>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
