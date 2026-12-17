"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Building2, MessageCircle, X } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { useTheme } from "@multica/ui/components/common/theme-provider";
import { useFeatureEnabled } from "@multica/core/config";
import { FACTORY_FLOOR_FLAG } from "@multica/core/feature-flags/keys";
import { factoryOptions } from "@multica/core/factory";
import { issueRouteRef, useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { useT } from "../../i18n";
import { CollectionPageState } from "../../layout/collection-page";
import { PageHeader } from "../../layout/page-header";
import { AppLink } from "../../navigation";
import { buildStations, type FloorCard, type Station } from "../lib/floor";
import { useDuration } from "../lib/use-duration";
import { FactoryBoard } from "./factory-board";
import { FactoryScene } from "./factory-scene";
import type { ScenePick } from "../lib/scene";
import { NeedsHuman } from "./needs-human";

function Header() {
  const { t } = useT("factory");
  return (
    <PageHeader>
      <h1 className="flex min-w-0 flex-1 items-center gap-2 px-2 text-body font-medium">
        <Building2 aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
        <span className="truncate">{t(($) => $.page.title)}</span>
      </h1>
    </PageHeader>
  );
}

function PickCard({ pick, station, onClose }: { pick: ScenePick; station: Station; onClose: () => void }) {
  const { t } = useT("factory");
  const p = useWorkspacePaths();
  const since = useDuration();
  const { name, id } = station.agent;
  const card = station.cards.find((c) => c.issue.id === pick.issueId) ?? station.cards[0];
  const state = (c: FloorCard) => c.state === "working" ? t(($) => $.card.working) : c.state === "blocked" ? t(($) => $.card.blocked) : t(($) => $.card.waiting);
  return (
    <div role="dialog" aria-label={name} className="absolute top-3 right-3 z-10 w-72 max-w-[calc(100%-1.5rem)] rounded-md border bg-popover p-3 text-popover-foreground shadow-floating">
      <div className="mb-2 flex items-center justify-between gap-2">
        <span className="truncate text-body font-medium">{name}</span>
        <IconButton label={t(($) => $.card.close)} size="icon-xs" onClick={onClose}><X /></IconButton>
      </div>
      {!card && <p className="text-body text-muted-foreground">{t(($) => $.card.napping)}</p>}
      {card && (
        <div className="flex flex-col gap-1.5 text-body">
          <AppLink href={p.issueDetail(issueRouteRef(card.issue))} className="flex gap-2 hover:underline">
            <span className="shrink-0 font-mono text-muted-foreground">{card.issue.identifier}</span>
            <span className="line-clamp-2">{card.issue.title}</span>
          </AppLink>
          <p className="text-caption text-muted-foreground">{state(card)} {t(($) => $.card.for, { duration: since(card.since) })}</p>
        </div>
      )}
      <AppLink href={p.chatWithAgent(id)} className="mt-3 flex items-center gap-1.5 text-caption font-medium text-brand hover:underline">
        <MessageCircle className="size-4" />{t(($) => $.card.chat)}
      </AppLink>
    </div>
  );
}

function FactoryPageContent({ wsId }: { wsId: string }) {
  const { t } = useT("factory");
  const { resolvedTheme } = useTheme();
  const { data, isLoading, isError } = useQuery(factoryOptions(wsId));
  const [pick, setPick] = useState<ScenePick | null>(null);
  const stations = useMemo(() => (data ? buildStations(data) : []), [data]);

  if (isLoading) return <CollectionPageState icon={Building2} title={t(($) => $.page.loading)} />;
  if (isError || !data) return <CollectionPageState icon={Building2} tone="destructive" title={t(($) => $.page.unavailable)} />;

  const picked = pick ? stations.find((s) => s.agent.id === pick.agentId) : undefined;
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-6 overflow-y-auto p-4">
      {stations.length === 0
        ? <CollectionPageState icon={Building2} title={t(($) => $.floor.no_agents)} />
        : (
          <FactoryScene
            key={JSON.stringify(stations.map((s) => [s.agent.id, s.agent.name]))}
            stations={stations}
            blocked={data.blocked.length}
            shipped={data.shipped_7d}
            dark={resolvedTheme !== "light"}
            onPick={setPick}
          >
            {pick && picked && <PickCard pick={pick} station={picked} onClose={() => setPick(null)} />}
          </FactoryScene>
        )}
      <NeedsHuman items={data.blocked} />
      <FactoryBoard stations={stations} />
    </div>
  );
}

/**
 * The factory floor: a read-only view of which agent holds which issue. With
 * the flag off, or for a guest, it shows a notice and fetches nothing.
 */
export function FactoryPage() {
  const { t } = useT("factory");
  const wsId = useCurrentWorkspace()?.id ?? "";
  const enabled = useFeatureEnabled(FACTORY_FLOOR_FLAG, false);
  const { role, isLoading } = useCurrentMember(wsId);
  const ready = enabled && !isLoading && role !== "guest";
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Header />
      {ready ? <FactoryPageContent key={wsId} wsId={wsId} /> : (!enabled || !isLoading) && (
        <CollectionPageState icon={Building2} title={t(($) => $.page.disabled)} />
      )}
    </div>
  );
}
