"use client";

import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useReducedMotion } from "@multica/core/appearance";
import { Button } from "@multica/ui/components/ui/button";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Compass, LayoutGrid, Maximize, Megaphone, Minimize2, Package, Pause, Play, RotateCcw } from "@multica/ui/icons";
import { useT } from "../../i18n";
import type { Station } from "../lib/floor";
import { mountFloor, type Feedback, type Labels, type Mode, type ScenePick } from "../lib/scene";
import { hotkeys } from "../lib/shift";
import { useDuration } from "../lib/use-duration";

interface Props {
  stations: Station[];
  blocked: number;
  shipped: number;
  dark: boolean;
  onPick: (pick: ScenePick | null) => void;
  children: ReactNode;
}

export function FactoryScene({ stations, blocked, shipped, dark, onPick, children }: Props) {
  const { t } = useT("factory");
  const since = useDuration();
  const reduced = useReducedMotion();
  const frame = useRef<HTMLElement>(null);
  const host = useRef<HTMLDivElement>(null);
  const api = useRef<ReturnType<typeof mountFloor>>(null);
  // FactoryPage keys this component by agent IDs and names, independent of task polling.
  const [names] = useState(() => stations.map((s) => s.agent.name));
  const [mode, setMode] = useState<Mode>("overview");
  const [failed, setFailed] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [canExpand, setCanExpand] = useState(false);
  const [feedback, setFeedback] = useState<Feedback>({ target: -1, napping: false, smoking: false });
  const walk = mode === "walk";
  const touring = mode === "tour" && !reduced;
  const target = names[feedback.target];

  useEffect(() => {
    const root = host.current;
    if (!root || failed) return;
    const scene = mountFloor(root, names, dark, reduced, {
      pick: onPick,
      feedback: setFeedback,
      lost: () => setFailed(true),
      stopTour: () => setMode("overview"),
    });
    api.current = scene;
    if (!scene) setFailed(true);
    return () => { scene?.dispose(); api.current = null; };
  }, [names, dark, reduced, onPick, failed]);

  useEffect(() => {
    api.current?.setMode(walk ? "walk" : touring ? "tour" : "overview");
  }, [walk, touring, dark, reduced]);

  useEffect(() => {
    const strings: Labels = {
      tag: (station) => {
        const card = station.cards[0];
        if (!card) return t(($) => $.floor.idle);
        const extra = station.cards.length > 1 ? " +" + (station.cards.length - 1) : "";
        const status = card.state === "blocked" ? t(($) => $.floor.blocked)
          : card.state === "waiting" ? t(($) => $.board.waiting) : since(card.since);
        return card.issue.identifier + extra + " · " + status;
      },
      yell: t(($) => $.walk.shout),
      cheers: t(($) => $.walk.cheers),
      sleeping: t(($) => $.walk.sleeping),
      reply: {
        working: t(($) => $.walk.working),
        waiting: t(($) => $.walk.waiting),
        blocked: t(($) => $.walk.blocked),
        idle: t(($) => $.walk.idle),
      },
    };
    api.current?.update(stations, strings);
  }, [stations, since, t, dark, reduced]);

  useEffect(() => {
    setCanExpand(!!document.fullscreenEnabled);
    const change = () => setExpanded(document.fullscreenElement === frame.current);
    document.addEventListener("fullscreenchange", change);
    return () => document.removeEventListener("fullscreenchange", change);
  }, []);

  function changeMode(next: Mode) {
    onPick(null);
    setMode(next);
    host.current?.focus({ preventScroll: true });
  }

  function keyboard(event: KeyboardEvent<HTMLElement>, down: boolean) {
    if (event.target instanceof HTMLSelectElement) return;
    if (down && (event.metaKey || event.altKey || event.ctrlKey || event.nativeEvent.isComposing)) return;
    if (event.code === "Escape" && down && (children || walk || touring)) {
      if (children) onPick(null);
      else changeMode("overview");
    } else if (walk) {
      const action = hotkeys[event.code];
      if (action) {
        if (down && !event.repeat) api.current?.act(action);
      } else if (!api.current?.key(event.code, down)) return;
      if (event.key === "Shift") return;
    } else return;
    event.preventDefault();
    event.stopPropagation();
  }

  const working = stations.filter((s) => s.mood === "working").length;
  const expandLabel = expanded ? t(($) => $.floor.exit_full) : t(($) => $.floor.full);
  const actions = {
    yell: t(($) => $.walk.yell),
    beer: t(($) => $.walk.beer),
    smoke: t(($) => $.walk.smoke),
    nap: t(($) => $.walk.nap),
  };
  return (
    <section
      ref={frame}
      aria-label={t(($) => $.floor.label)}
      className="flex min-w-0 shrink-0 flex-col overflow-hidden rounded-lg border bg-background"
      onKeyDown={(e) => keyboard(e, true)}
      onKeyUp={(e) => keyboard(e, false)}
      onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) api.current?.stop(); }}
    >
      <header className="flex flex-wrap items-center justify-between gap-2 border-b bg-card px-3 py-2">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-caption text-muted-foreground">
          <span className="inline-flex items-center gap-1.5">
            <span className="size-2 rounded-full bg-success" />
            <NumberFlow className="font-mono font-semibold text-foreground" value={working} />
            {t(($) => $.board.working)}
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="size-2 rounded-full bg-warning" />
            <NumberFlow className="font-mono font-semibold text-foreground" value={blocked} />
            {t(($) => $.floor.blocked)}
          </span>
          <span className="inline-flex items-center gap-1.5">
            <Package className="size-4" />
            <NumberFlow className="font-mono font-semibold text-foreground" value={shipped} />
            {t(($) => $.floor.week)}
          </span>
        </div>
        {!failed && (
          <div className="flex flex-wrap items-center gap-1">
            <Button size="sm" variant="brand" onClick={() => changeMode(walk ? "overview" : "walk")}>
              {walk ? <LayoutGrid /> : <Compass />}
              {walk ? t(($) => $.floor.overview) : t(($) => $.floor.walk)}
            </Button>
            {!walk && !reduced && (
              <Button size="sm" variant="ghost" aria-pressed={touring} onClick={() => changeMode(touring ? "overview" : "tour")}>
                {touring ? <Pause /> : <Play />}
                {touring ? t(($) => $.floor.stop_tour) : t(($) => $.floor.tour)}
              </Button>
            )}
            <Button size="icon-sm" variant="ghost" aria-label={t(($) => $.floor.reset)} title={t(($) => $.floor.reset)}
              onClick={() => { if (touring) changeMode("overview"); else api.current?.reset(); }}>
              <RotateCcw />
            </Button>
            {canExpand && (
              <Button size="icon-sm" variant="ghost" aria-label={expandLabel} title={expandLabel}
                onClick={() => {
                  const request = expanded ? document.exitFullscreen() : frame.current?.requestFullscreen();
                  void request?.catch(() => setCanExpand(false));
                }}>
                {expanded ? <Minimize2 /> : <Maximize />}
              </Button>
            )}
          </div>
        )}
      </header>
      {failed ? (
        <p role="status" className="p-6 text-center text-body text-muted-foreground">{t(($) => $.floor.no_webgl)}</p>
      ) : (
        <>
          <div className="relative isolate h-[clamp(22rem,62vh,52rem)] grow overflow-hidden">
            <div ref={host} tabIndex={0} role="group" aria-label={t(($) => $.floor.label)}
              className="absolute inset-0 overflow-hidden focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset" />
            {children}
          </div>
          <footer className="flex min-h-11 flex-wrap items-center justify-between gap-2 border-t bg-card px-3 py-2 text-caption text-muted-foreground">
            <span>{walk ? t(($) => $.walk.hint) : t(($) => $.floor.hint)}</span>
            {walk && (
              <div className="flex flex-wrap items-center gap-1">
                <select
                  aria-label={t(($) => $.walk.visit)}
                  title={t(($) => $.walk.visit)}
                  className="mr-1 h-7 max-w-36 rounded-md border bg-background px-2 text-label font-medium text-foreground focus-visible:ring-2 focus-visible:ring-ring"
                  value={target === undefined ? "" : feedback.target}
                  onChange={(event) => {
                    api.current?.visit(Number(event.currentTarget.value));
                    host.current?.focus({ preventScroll: true });
                    onPick(null);
                  }}
                >
                  <option disabled value="">{t(($) => $.walk.approach)}</option>
                  {names.map((name, index) => <option key={stations[index]!.agent.id} value={index}>{name}</option>)}
                </select>
                {Object.entries(hotkeys).map(([code, action]) => (
                  <Button key={action} variant="outline" size="sm"
                    disabled={action === "yell" && feedback.target < 0}
                    aria-pressed={action === "smoke" ? feedback.smoking : action === "nap" ? feedback.napping : undefined}
                    title={action === "yell" ? t(($) => $.walk.local) : actions[action]}
                    onClick={() => {
                      api.current?.act(action);
                      host.current?.focus({ preventScroll: true });
                    }}>
                    {action === "yell" && <Megaphone />}
                    {actions[action]}
                    <kbd className="rounded-sm border px-1 font-mono text-micro text-muted-foreground">{code.slice(-1)}</kbd>
                  </Button>
                ))}
              </div>
            )}
          </footer>
        </>
      )}
    </section>
  );
}
