"use client";

import { useEffect, useState } from "react";
import { useT } from "../../i18n";
import { minutesSince } from "./floor";

/** A compact "2h 34m" since an ISO time, re-rendered every half minute. */
export function useDuration() {
  const { t } = useT("factory");
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 30_000);
    return () => window.clearInterval(id);
  }, []);
  return (iso: string) => {
    const m = minutesSince(iso, now);
    if (m < 60) return t(($) => $.duration.m, { m });
    if (m < 60 * 24) return t(($) => $.duration.hm, { h: Math.floor(m / 60), m: m % 60 });
    return t(($) => $.duration.dh, { d: Math.floor(m / 1440), h: Math.floor((m % 1440) / 60) });
  };
}
