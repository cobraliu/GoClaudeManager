import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { listAllFiles } from "../api/sessionApi";
import { FileIcon } from "./FileIcon";
import { errText } from "./toast";

// Quick open (Ctrl/Cmd+P): fuzzy-find any file in the session by typing a few
// letters of its path ("cpane" → components/CodePane.tsx). The whole path list
// is fetched once per open (cached briefly) and matched on the client. With an
// empty query it lists recently opened files.

const RECENT_MAX = 15;
const recentKey = (sessionId: string) => `quickopen.recent.${sessionId}`;

export function getRecentFiles(sessionId: string): string[] {
  try { return JSON.parse(localStorage.getItem(recentKey(sessionId)) || "[]") as string[]; } catch { return []; }
}

/** Remember a file the user opened (most recent first). */
export function rememberRecentFile(sessionId: string, path: string) {
  try {
    const list = [path, ...getRecentFiles(sessionId).filter((p) => p !== path)].slice(0, RECENT_MAX);
    localStorage.setItem(recentKey(sessionId), JSON.stringify(list));
  } catch { /* storage full / disabled */ }
}

// Path list cache: reopening right away (or after a pick) needn't re-walk the tree.
const cache = new Map<string, { at: number; paths: string[]; truncated: boolean }>();
const CACHE_MS = 30_000;

/** Fuzzy score of `q` (lowercase, no spaces) against `path`; null = no match.
 *  Subsequence match, preferring the file name, segment starts and runs of
 *  consecutive characters, and shorter paths. `hits` = matched char indexes. */
export function fuzzyScore(path: string, q: string): { score: number; hits: number[] } | null {
  const lower = path.toLowerCase();
  const baseStart = path.lastIndexOf("/") + 1;
  // Fast path: a plain substring of the file name ranks highest.
  const inBase = lower.indexOf(q, baseStart);
  if (inBase >= 0) {
    const hits = Array.from({ length: q.length }, (_, i) => inBase + i);
    return { score: 1000 + (inBase === baseStart ? 200 : 0) - path.length, hits };
  }
  const hits: number[] = [];
  let score = 0, pi = 0, prev = -2;
  for (let qi = 0; qi < q.length; qi++) {
    const c = q[qi];
    while (pi < lower.length && lower[pi] !== c) pi++;
    if (pi >= lower.length) return null;
    const ch = path[pi];
    const before = pi > 0 ? path[pi - 1] : "/";
    let s = 1;
    if (pi === prev + 1) s += 5;                                   // consecutive
    if (before === "/" || before === "_" || before === "-" || before === ".") s += 4; // segment start
    else if (ch >= "A" && ch <= "Z" && before >= "a" && before <= "z") s += 3;      // camelCase hump
    if (pi >= baseStart) s += 2;                                   // in the file name
    score += s;
    hits.push(pi);
    prev = pi;
    pi++;
  }
  return { score: score - path.length * 0.05, hits };
}

function Highlighted({ text, offset, hits }: { text: string; offset: number; hits: Set<number> }) {
  return (
    <>
      {Array.from(text).map((ch, i) => hits.has(offset + i)
        ? <span key={i} style={{ color: "#facc15", fontWeight: 700 }}>{ch}</span>
        : <span key={i}>{ch}</span>)}
    </>
  );
}

export function QuickOpen({ sessionId, showHidden, onPick, onClose }: {
  sessionId: string;
  showHidden?: boolean;
  onPick: (path: string) => void;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [paths, setPaths] = useState<string[] | null>(null);
  const [truncated, setTruncated] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [sel, setSel] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const key = `${sessionId}:${showHidden ? 1 : 0}`;
    const c = cache.get(key);
    if (c && Date.now() - c.at < CACHE_MS) { setPaths(c.paths); setTruncated(c.truncated); return; }
    let live = true;
    listAllFiles(sessionId, showHidden).then((r) => {
      cache.set(key, { at: Date.now(), paths: r.paths, truncated: r.truncated });
      if (live) { setPaths(r.paths); setTruncated(r.truncated); }
    }, (e) => live && setErr(errText(e)));
    return () => { live = false; };
  }, [sessionId, showHidden]);

  const results = useMemo(() => {
    const q = query.toLowerCase().replace(/\s+/g, "");
    if (!q) {
      const all = paths ? new Set(paths) : null;
      return getRecentFiles(sessionId)
        .filter((p) => !all || all.has(p))
        .map((p) => ({ path: p, hits: [] as number[], recent: true }));
    }
    if (!paths) return [];
    const scored: { path: string; hits: number[]; score: number; recent: boolean }[] = [];
    for (const p of paths) {
      const m = fuzzyScore(p, q);
      if (m) scored.push({ path: p, hits: m.hits, score: m.score, recent: false });
    }
    scored.sort((a, b) => b.score - a.score || a.path.length - b.path.length);
    return scored.slice(0, 60);
  }, [query, paths, sessionId]);

  useEffect(() => { setSel(0); }, [query]);
  useEffect(() => {
    listRef.current?.querySelector(`[data-qo-idx="${sel}"]`)?.scrollIntoView({ block: "nearest" });
  }, [sel]);

  const pick = (p: string | undefined) => { if (p) { onPick(p); onClose(); } };

  return createPortal(
    <div
      onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}
      style={{ position: "fixed", inset: 0, zIndex: 10000, background: "rgba(0,0,0,0.35)", display: "flex", justifyContent: "center", alignItems: "flex-start", paddingTop: "12vh" }}
    >
      <div style={{ width: "min(640px, 94vw)", background: "var(--bg-modal)", border: "1px solid var(--border)", borderRadius: 8, boxShadow: "0 12px 40px rgba(0,0,0,0.5)", overflow: "hidden", display: "flex", flexDirection: "column", maxHeight: "70vh" }}>
        <input
          autoFocus
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); onClose(); }
            else if (e.key === "ArrowDown" || (e.ctrlKey && e.key === "n")) { e.preventDefault(); setSel((i) => Math.min(results.length - 1, i + 1)); }
            else if (e.key === "ArrowUp" || (e.ctrlKey && e.key === "p")) { e.preventDefault(); setSel((i) => Math.max(0, i - 1)); }
            else if (e.key === "Enter") { e.preventDefault(); pick(results[sel]?.path); }
          }}
          placeholder="Go to file… (type part of a path, e.g. cpane → CodePane.tsx)"
          spellCheck={false}
          style={{ fontSize: 14, padding: "10px 14px", background: "var(--bg-base)", color: "var(--text)", border: "none", borderBottom: "1px solid var(--border)", outline: "none", fontFamily: "monospace" }}
        />
        <div ref={listRef} style={{ overflowY: "auto", minHeight: 0 }}>
          {err && <div style={{ padding: 12, color: "var(--accent-red)", fontSize: 12 }}>{err}</div>}
          {!err && !paths && query && <div style={{ padding: 12, color: "var(--text-faint)", fontSize: 12 }}>Indexing files…</div>}
          {!err && results.length === 0 && (paths || !query) && (
            <div style={{ padding: 12, color: "var(--text-faint)", fontSize: 12 }}>
              {query ? "No matching files" : "No recent files — start typing to search"}
            </div>
          )}
          {!query && results.length > 0 && <div style={{ padding: "5px 14px 2px", fontSize: 10, color: "var(--text-faint)", textTransform: "uppercase", letterSpacing: "0.05em" }}>Recently opened</div>}
          {results.map((r, i) => {
            const slash = r.path.lastIndexOf("/");
            const base = r.path.slice(slash + 1);
            const dir = slash >= 0 ? r.path.slice(0, slash) : "";
            const hits = new Set(r.hits);
            return (
              <div
                key={r.path}
                data-qo-idx={i}
                onMouseMove={() => { if (sel !== i) setSel(i); }}
                onClick={() => pick(r.path)}
                style={{
                  display: "flex", alignItems: "center", gap: 8, padding: "4px 14px", cursor: "pointer", fontSize: 13,
                  background: i === sel ? "var(--bg-hover)" : "transparent",
                  borderLeft: i === sel ? "2px solid var(--accent-blue)" : "2px solid transparent",
                }}
              >
                <FileIcon name={base} />
                <span style={{ color: "var(--text)", whiteSpace: "nowrap" }}><Highlighted text={base} offset={slash + 1} hits={hits} /></span>
                <span style={{ color: "var(--text-faint)", fontSize: 11, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", minWidth: 0, direction: "rtl", textAlign: "left" }}>
                  <bdi><Highlighted text={dir} offset={0} hits={hits} /></bdi>
                </span>
              </div>
            );
          })}
        </div>
        <div style={{ padding: "4px 14px", fontSize: 10, color: "var(--text-faint)", borderTop: "1px solid var(--bg-hover)", display: "flex", gap: 12 }}>
          <span>↑↓ select · Enter open · Esc close</span>
          {paths && <span style={{ marginLeft: "auto" }}>{paths.length.toLocaleString()} files{truncated ? " (list capped)" : ""}</span>}
        </div>
      </div>
    </div>,
    document.body,
  );
}
