import { useEffect, useRef, useState } from "react";
import { getFileStat, type FileStat } from "../api/sessionApi";

// "ⓘ" button that pops up a file's metadata: the four timestamps (created /
// accessed / modified / changed), size, type, permissions, owner. Fetched
// fresh on every open so the times are current.

export function fmtTime(sec: number | null): string {
  if (sec == null) return "—";
  const d = new Date(sec * 1000);
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

export function ago(sec: number | null): string {
  if (sec == null) return "";
  const s = Math.max(0, Date.now() / 1000 - sec);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d ago`;
  if (s < 86400 * 365) return `${Math.floor(s / 86400 / 30)}mo ago`;
  return `${(s / 86400 / 365).toFixed(1)}y ago`;
}

export function humanSize(n: number): string {
  if (n < 1024) return `${n} B`;
  const u = ["KB", "MB", "GB", "TB"];
  let v = n / 1024, i = 0;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return `${v.toFixed(v < 10 ? 2 : 1)} ${u[i]} (${n.toLocaleString()} B)`;
}

export function FileInfoButton({ sessionId, path, size = 14 }: { sessionId: string; path: string; size?: number }) {
  const [open, setOpen] = useState(false);
  const [info, setInfo] = useState<FileStat | null>(null);
  const [error, setError] = useState<string | null>(null);
  const boxRef = useRef<HTMLSpanElement>(null);

  useEffect(() => { setOpen(false); }, [path]);

  useEffect(() => {
    if (!open) return;
    let alive = true;
    setInfo(null); setError(null);
    getFileStat(sessionId, path)
      .then((d) => { if (alive) setInfo(d); })
      .catch((e) => { if (alive) setError(String(e?.message ?? e)); });
    const onDown = (e: MouseEvent | TouchEvent) => {
      if (boxRef.current && !boxRef.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("touchstart", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      alive = false;
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("touchstart", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, sessionId, path]);

  const row = (label: string, value: React.ReactNode, hint?: string) => (
    <div style={{ display: "contents" }}>
      <span style={{ color: "var(--text-faint)", whiteSpace: "nowrap" }} title={hint}>{label}{hint ? " ⓘ" : ""}</span>
      <span style={{ color: "var(--text-body, var(--text-primary))", wordBreak: "break-all" }}>{value}</span>
    </div>
  );
  const time = (sec: number | null) => sec == null ? "—" : (
    <span style={{ fontFamily: "monospace" }}>{fmtTime(sec)} <span style={{ color: "var(--text-faint)" }}>· {ago(sec)}</span></span>
  );

  return (
    <span ref={boxRef} style={{ position: "relative", display: "inline-flex", flexShrink: 0 }}>
      <button
        onClick={() => setOpen((v) => !v)}
        title="File info (times, size, permissions)"
        style={{
          marginLeft: 6, background: "transparent", border: "none", padding: "0 2px", cursor: "pointer",
          color: open ? "var(--accent-blue)" : "var(--text-muted)", fontSize: size, lineHeight: 1,
        }}
      >ⓘ</button>
      {open && (
        <div style={{
          position: "absolute", top: "calc(100% + 6px)", right: 0, zIndex: 1000,
          width: "max-content", maxWidth: "min(420px, calc(100vw - 24px))",
          background: "var(--bg-modal)", border: "1px solid var(--border)", borderRadius: 6,
          boxShadow: "0 6px 24px rgba(0,0,0,0.35)", padding: "10px 12px", fontSize: 12, textAlign: "left",
        }}>
          {error && <div style={{ color: "var(--accent-red)" }}>{error}</div>}
          {!error && !info && <div style={{ color: "var(--text-muted)" }}>Loading…</div>}
          {info && (
            <div style={{ display: "grid", gridTemplateColumns: "auto 1fr", columnGap: 12, rowGap: 5 }}>
              {row("Path", <span style={{ fontFamily: "monospace" }}>{info.abs}</span>)}
              {row("Type", info.type + (info.link_target ? ` → ${info.link_target}` : ""))}
              {info.type !== "dir" && row("Size", humanSize(info.size))}
              {row("Created", info.times.birth == null ? <span style={{ color: "var(--text-faint)" }}>not recorded by this filesystem</span> : time(info.times.birth), "Birth time (statx btime)")}
              {row("Modified", time(info.times.modify), "Content last written (mtime)")}
              {row("Changed", time(info.times.change), "Content or metadata (permissions, owner, rename) last changed (ctime)")}
              {row("Accessed", time(info.times.access), "Last read (atime). Usually updated at most once a day (relatime), so it may lag.")}
              {row("Mode", <span style={{ fontFamily: "monospace" }}>{info.mode} ({info.perm})</span>)}
              {(info.owner || info.group) && row("Owner", `${info.owner ?? "?"} : ${info.group ?? "?"}`)}
              {info.inode != null && row("Inode", <span style={{ fontFamily: "monospace" }}>{info.inode}{info.nlink && info.nlink > 1 ? ` · ${info.nlink} links` : ""}</span>)}
            </div>
          )}
        </div>
      )}
    </span>
  );
}
