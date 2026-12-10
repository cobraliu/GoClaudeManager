import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { getFileStat, type FileStat } from "../api/sessionApi";
import { ago, fmtTime, humanSize } from "./FileInfoButton";

// Hover card for file-tree rows: created / modified / changed / accessed times,
// plus size for files. One zone per tree, event-delegated — rows only need a
// `data-fs-path` attribute, so existing row hover handlers stay untouched.
//
//   <FileHoverZone sessionId={sid}>
//     <div data-fs-path="src/a.ts">a.ts</div>
//   </FileHoverZone>

const SHOW_DELAY_MS = 450;
const CACHE_TTL_MS = 15_000;

const statCache = new Map<string, { at: number; stat: FileStat }>();

function cachedStat(sessionId: string, path: string): Promise<FileStat> {
  const key = `${sessionId}\x00${path}`;
  const hit = statCache.get(key);
  if (hit && Date.now() - hit.at < CACHE_TTL_MS) return Promise.resolve(hit.stat);
  return getFileStat(sessionId, path).then((stat) => {
    statCache.set(key, { at: Date.now(), stat });
    if (statCache.size > 500) statCache.delete(statCache.keys().next().value!);
    return stat;
  });
}

const canHover = () => typeof window !== "undefined" && window.matchMedia?.("(hover: hover)").matches;

interface CardState { path: string; rect: DOMRect; stat: FileStat | null; error: string | null }

export function FileHoverZone({ sessionId, children }: { sessionId: string; children: React.ReactNode }) {
  const [card, setCard] = useState<CardState | null>(null);
  const currentPath = useRef<string | null>(null);
  const timer = useRef<number | undefined>(undefined);

  const hide = useCallback(() => {
    window.clearTimeout(timer.current);
    currentPath.current = null;
    setCard(null);
  }, []);

  const onMouseOver = useCallback((e: React.MouseEvent) => {
    const row = (e.target as HTMLElement).closest?.("[data-fs-path]") as HTMLElement | null;
    const path = row?.dataset.fsPath ?? null;
    if (path === currentPath.current) return;
    hide();
    if (!row || !path || !canHover()) return;
    currentPath.current = path;
    timer.current = window.setTimeout(() => {
      if (currentPath.current !== path || !row.isConnected) return;
      setCard({ path, rect: row.getBoundingClientRect(), stat: null, error: null });
      cachedStat(sessionId, path)
        .then((stat) => { if (currentPath.current === path) setCard((c) => c && c.path === path ? { ...c, stat } : c); })
        .catch((err) => { if (currentPath.current === path) setCard((c) => c && c.path === path ? { ...c, error: String(err?.message ?? err) } : c); });
    }, SHOW_DELAY_MS);
  }, [sessionId, hide]);

  // Anything that moves or acts on the row dismisses the card.
  useEffect(() => {
    if (!card) return;
    const off = () => hide();
    window.addEventListener("scroll", off, true);
    window.addEventListener("mousedown", off, true);
    window.addEventListener("keydown", off, true);
    window.addEventListener("blur", off);
    return () => {
      window.removeEventListener("scroll", off, true);
      window.removeEventListener("mousedown", off, true);
      window.removeEventListener("keydown", off, true);
      window.removeEventListener("blur", off);
    };
  }, [card, hide]);

  useEffect(() => () => window.clearTimeout(timer.current), []);
  useEffect(() => { hide(); }, [sessionId, hide]);

  return (
    <div style={{ display: "contents" }} onMouseOver={onMouseOver} onMouseLeave={hide}>
      {children}
      {card && createPortal(<HoverCard card={card} />, document.body)}
    </div>
  );
}

function HoverCard({ card }: { card: CardState }) {
  const ref = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);

  // Prefer the right of the row (the tree is a left-side panel); flip left and
  // clamp vertically so it never leaves the viewport.
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const { width, height } = el.getBoundingClientRect();
    const vw = window.innerWidth, vh = window.innerHeight, m = 8;
    let left = card.rect.right + m;
    if (left + width > vw - m) left = Math.max(m, card.rect.left - width - m);
    if (left < m || left + width > vw - m) left = Math.max(m, Math.min(card.rect.left, vw - width - m));
    const top = Math.max(m, Math.min(card.rect.top, vh - height - m));
    setPos({ left, top });
  }, [card]);

  const { stat, error } = card;
  const name = card.path.split("/").pop() || card.path;
  const label = (s: string) => <span style={{ color: "var(--text-faint)", whiteSpace: "nowrap" }}>{s}</span>;
  const time = (sec: number | null, missing = "—") => sec == null
    ? <span style={{ color: "var(--text-faint)" }}>{missing}</span>
    : <span style={{ fontFamily: "monospace" }}>{fmtTime(sec)} <span style={{ color: "var(--text-faint)" }}>· {ago(sec)}</span></span>;

  return (
    <div
      ref={ref}
      style={{
        position: "fixed", left: pos?.left ?? -9999, top: pos?.top ?? -9999, zIndex: 3000,
        pointerEvents: "none", width: "max-content", maxWidth: "min(440px, calc(100vw - 16px))",
        background: "var(--bg-modal)", border: "1px solid var(--border)", borderRadius: 6,
        boxShadow: "0 6px 24px rgba(0,0,0,0.35)", padding: "8px 11px", fontSize: 12, textAlign: "left",
      }}
    >
      <div style={{ fontWeight: 600, color: "var(--text-primary)", wordBreak: "break-all", marginBottom: 2 }}>{name}</div>
      <div style={{ fontFamily: "monospace", fontSize: 11, color: "var(--text-faint)", wordBreak: "break-all", marginBottom: 6 }}>{card.path}</div>
      {error && <div style={{ color: "var(--accent-red)" }}>{error}</div>}
      {!error && !stat && <div style={{ color: "var(--text-muted)" }}>Loading…</div>}
      {stat && (
        <div style={{ display: "grid", gridTemplateColumns: "auto 1fr", columnGap: 12, rowGap: 4 }}>
          {label("Type")}<span>{stat.type === "dir" ? "Folder" : stat.type === "symlink" ? `Symlink → ${stat.link_target ?? "?"}` : "File"}</span>
          {stat.type !== "dir" && <>{label("Size")}<span>{humanSize(stat.size)}</span></>}
          {label("Created")}{time(stat.times.birth, "not recorded by this filesystem")}
          {label("Modified")}{time(stat.times.modify)}
          {label("Changed")}{time(stat.times.change)}
          {label("Accessed")}{time(stat.times.access)}
          {label("Mode")}<span style={{ fontFamily: "monospace" }}>{stat.mode} ({stat.perm})</span>
          {(stat.owner || stat.group) && <>{label("Owner")}<span>{`${stat.owner ?? "?"} : ${stat.group ?? "?"}`}</span></>}
        </div>
      )}
    </div>
  );
}
