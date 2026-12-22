import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ExternalTextView } from "./CodePane";
import { getMediaViewFile, getMediaViewInfo, getMediaViewText, mediaViewUrl, type FileData, type MediaViewEntry, type MediaViewInfo } from "../api/sessionApi";
import { ago, fmtTime, humanSize } from "./FileInfoButton";
import { copyText } from "./FileEditorModal";

// Media viewer: open an image/video/text file by path — mainly files a session wrote to
// /tmp, which the FILES tree (cwd only) can't reach. A directory path lists
// its subdirs + media files (newest first) so you can browse to the file.

const LAST_KEY = "mediaview.lastPath";
const RECENT_KEY = "mediaview.recentDirs";
const PINS_KEY = "mediaview.pins";

function loadList(key: string): string[] {
  try { const v = JSON.parse(localStorage.getItem(key) || "[]"); return Array.isArray(v) ? v.filter((x) => typeof x === "string") : []; } catch { return []; }
}
function saveList(key: string, list: string[]) {
  try { localStorage.setItem(key, JSON.stringify(list)); } catch { /* ignore */ }
}

function parentOf(p: string): string {
  const t = p.replace(/\/+$/, "");
  const i = t.lastIndexOf("/");
  return i <= 0 ? "/" : t.slice(0, i);
}

export function MediaViewModal({ sessionId, initialPath, onClose }: { sessionId: string; initialPath?: string; onClose: () => void }) {
  const [input, setInput] = useState(() => initialPath || localStorage.getItem(LAST_KEY) || "/tmp");
  const [dir, setDir] = useState<MediaViewInfo | null>(null);
  const [file, setFile] = useState<MediaViewEntry | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [actualSize, setActualSize] = useState(false);
  const [narrow, setNarrow] = useState(() => window.innerWidth < 760);
  const reqSeq = useRef(0);
  // Folder list filter (type to narrow a big /tmp), recent + pinned folders.
  const [filter, setFilter] = useState("");
  const [recentDirs, setRecentDirs] = useState<string[]>(() => loadList(RECENT_KEY));
  const [pins, setPins] = useState<string[]>(() => loadList(PINS_KEY));
  const [placesOpen, setPlacesOpen] = useState(false);
  const rememberDir = (p: string) => setRecentDirs((prev) => {
    const next = [p, ...prev.filter((x) => x !== p)].slice(0, 8);
    saveList(RECENT_KEY, next);
    return next;
  });
  const togglePin = (p: string) => setPins((prev) => {
    const next = prev.includes(p) ? prev.filter((x) => x !== p) : [...prev, p];
    saveList(PINS_KEY, next);
    return next;
  });

  useEffect(() => {
    const onResize = () => setNarrow(window.innerWidth < 760);
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  const loadDir = useCallback(async (path: string, select?: string) => {
    const seq = ++reqSeq.current;
    setLoading(true);
    setError(null);
    try {
      const info = await getMediaViewInfo(sessionId, path);
      if (seq !== reqSeq.current) return;
      if (info.kind === "dir") {
        setDir(info);
        rememberDir(info.path);
        setInput(info.path);
        localStorage.setItem(LAST_KEY, info.path);
        if (select !== undefined) setFile(info.entries?.find((e) => e.path === select) ?? null);
      } else {
        // A file: show it, and list its folder so neighbours are one click away.
        const entry: MediaViewEntry = { name: info.path.split("/").pop() || info.path, path: info.path, kind: info.kind, size: info.size ?? 0, mtime: info.mtime };
        setFile(entry);
        setActualSize(false);
        setInput(info.path);
        localStorage.setItem(LAST_KEY, info.path);
        const parent = await getMediaViewInfo(sessionId, parentOf(info.path)).catch(() => null);
        if (seq === reqSeq.current && parent?.kind === "dir") {
          setDir(parent);
          rememberDir(parent.path);
        }
      }
    } catch (e) {
      if (seq === reqSeq.current) setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (seq === reqSeq.current) setLoading(false);
    }
  }, [sessionId]);

  useEffect(() => { void loadDir(input); }, []); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => { setFilter(""); }, [dir?.path]); // new folder → clear the filter
  const shown = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const all = dir?.entries ?? [];
    return q ? all.filter((e) => e.name.toLowerCase().includes(q)) : all;
  }, [dir, filter]);
  const media = useMemo(() => shown.filter((e) => e.kind !== "dir"), [shown]);
  const idx = file ? media.findIndex((e) => e.path === file.path) : -1;
  const step = useCallback((d: number) => {
    if (!media.length) return;
    const next = media[(idx + d + media.length) % media.length];
    setFile(next);
    setActualSize(false);
    setInput(next.path);
  }, [media, idx]);

  const pick = (e: MediaViewEntry) => {
    if (e.kind === "dir") { setFile(null); void loadDir(e.path); return; }
    setFile(e);
    setActualSize(false);
    setInput(e.path);
    localStorage.setItem(LAST_KEY, e.path);
  };

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (e.defaultPrevented) return;
        if (placesOpen) setPlacesOpen(false); else onClose();
        return;
      }
      const t = e.target as HTMLElement | null;
      if (t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA")) return;
      if (e.key === "ArrowRight" || e.key === "ArrowDown") { e.preventDefault(); step(1); }
      if (e.key === "ArrowLeft" || e.key === "ArrowUp") { e.preventDefault(); step(-1); }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose, step, placesOpen]);

  // Copy feedback: which button just copied ("path" | "content" | "error").
  const [copied, setCopied] = useState<string | null>(null);
  const copiedTimer = useRef<number | undefined>(undefined);
  const flash = (what: string) => {
    setCopied(what);
    window.clearTimeout(copiedTimer.current);
    copiedTimer.current = window.setTimeout(() => setCopied(null), 1500);
  };
  useEffect(() => () => window.clearTimeout(copiedTimer.current), []);
  const copyPath = () => { if (file) { copyText(file.path); flash("path"); } };
  const copyContent = async () => {
    if (!file) return;
    try {
      const r = await getMediaViewText(sessionId, file.path, 16 << 20);
      copyText(r.text);
      flash(r.truncated ? "content-trunc" : "content");
    } catch { flash("error"); }
  };

  const btn: React.CSSProperties = {
    background: "var(--border)", color: "var(--text-secondary)", fontSize: 11, padding: "3px 9px",
    border: "1px solid var(--text-faintest)", borderRadius: 4, cursor: "pointer", flexShrink: 0, whiteSpace: "nowrap",
  };

  const list = (
    <div style={{ overflowY: "auto", fontSize: 12, minHeight: 0, flex: narrow ? "0 0 32%" : undefined, width: narrow ? undefined : 270, flexShrink: 0, borderRight: narrow ? "none" : "1px solid var(--bg-hover)", borderBottom: narrow ? "1px solid var(--bg-hover)" : "none" }}>
      {dir && (
        <>
          <div style={{ padding: "4px 10px", color: "var(--text-faint)", fontSize: 11, borderBottom: "1px solid var(--bg-hover)", position: "sticky", top: 0, background: "var(--bg-modal)" }}>
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Escape" && filter) { e.preventDefault(); e.stopPropagation(); setFilter(""); }
                else if (e.key === "Enter" && shown[0]) { e.preventDefault(); pick(shown[0]); }
              }}
              placeholder="Filter this folder…"
              spellCheck={false}
              style={{ width: "100%", boxSizing: "border-box", fontSize: 11, padding: "2px 6px", marginBottom: 3, background: "var(--bg-base)", color: "var(--text-primary)", border: "1px solid var(--border)", borderRadius: 3, outline: "none" }}
            />
            {filter ? `${shown.length} of ${dir.entries?.length ?? 0} match` : `${media.length} files`}{dir.skipped ? ` · ${dir.skipped} binary/other hidden` : ""}{dir.truncated ? " · truncated" : ""}
          </div>
          {dir.path !== "/" && (
            <Row icon="↰" name=".." sub="parent folder" active={false} onClick={() => { setFile(null); void loadDir(parentOf(dir.path)); }} />
          )}
          {shown.map((e) => (
            <Row
              key={e.path}
              icon={e.kind === "dir" ? "📁" : e.kind === "image" ? "🖼" : e.kind === "video" ? "🎬" : "📄"}
              name={e.name}
              sub={e.kind === "dir" ? ago(e.mtime) : `${humanSize(e.size)} · ${ago(e.mtime)}`}
              title={`${e.path}\n${fmtTime(e.mtime)}`}
              active={file?.path === e.path}
              onClick={() => pick(e)}
            />
          ))}
          {filter && shown.length === 0 && <div style={{ padding: 12, color: "var(--text-faint)" }}>Nothing matches “{filter}”.</div>}
          {dir.entries?.length === 0 && <div style={{ padding: 12, color: "var(--text-faint)" }}>No images, videos, text files or folders here.</div>}
        </>
      )}
    </div>
  );

  const preview = (
    <div style={{ flex: 1, minWidth: 0, minHeight: 0, display: "flex", flexDirection: "column" }}>
      {file ? (
        <>
          <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "5px 10px", borderBottom: "1px solid var(--bg-hover)", fontSize: 11, color: "var(--text-muted)", flexWrap: "wrap" }}>
            <span style={{ color: "var(--text-primary)", fontWeight: 600, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", maxWidth: "100%" }} title={file.path}>{file.name}</span>
            <span>{humanSize(file.size)} · {fmtTime(file.mtime)}</span>
            {idx >= 0 && media.length > 1 && <span>· {idx + 1}/{media.length}</span>}
            <div style={{ flex: 1 }} />
            {media.length > 1 && <><button style={btn} onClick={() => step(-1)} title="Previous (←)">‹</button><button style={btn} onClick={() => step(1)} title="Next (→)">›</button></>}
            {file.kind === "image" && <button style={btn} onClick={() => setActualSize((v) => !v)}>{actualSize ? "Fit" : "1:1"}</button>}
            <button style={btn} onClick={copyPath} title={`Copy absolute path\n${file.path}`}>{copied === "path" ? "✓ Copied" : "Copy path"}</button>
            {file.kind === "text" && (
              <button style={btn} onClick={() => void copyContent()} title="Copy the whole file's text (up to 16 MB)">
                {copied === "content" ? "✓ Copied" : copied === "content-trunc" ? "✓ Copied first 16 MB" : copied === "error" ? "Copy failed" : "Copy content"}
              </button>
            )}
            <a style={{ ...btn, textDecoration: "none" }} href={mediaViewUrl(sessionId, file.path)} target="_blank" rel="noreferrer">Open in tab</a>
            <a style={{ ...btn, textDecoration: "none" }} href={mediaViewUrl(sessionId, file.path, true)}>Download</a>
          </div>
          {file.kind === "text" ? (
            <TextView key={file.path + file.mtime} sessionId={sessionId} path={file.path} />
          ) : (
          <div style={{ flex: 1, minHeight: 0, overflow: "auto", display: "flex", alignItems: actualSize ? "flex-start" : "center", justifyContent: actualSize ? "flex-start" : "center", background: "var(--bg-deep)", padding: 8 }}>
            {file.kind === "image" ? (
              <img
                key={file.path + file.mtime}
                src={mediaViewUrl(sessionId, file.path)}
                alt={file.name}
                onClick={() => setActualSize((v) => !v)}
                style={actualSize ? { cursor: "zoom-out" } : { maxWidth: "100%", maxHeight: "100%", objectFit: "contain", cursor: "zoom-in" }}
              />
            ) : (
              <video key={file.path + file.mtime} src={mediaViewUrl(sessionId, file.path)} controls preload="metadata" style={{ maxWidth: "100%", maxHeight: "100%" }} />
            )}
          </div>
          )}
        </>
      ) : (
        <div style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center", color: "var(--text-faint)", fontSize: 12, padding: 16, textAlign: "center" }}>
          {loading ? "Loading…" : "Pick an image, video or text file, or enter a path above."}
        </div>
      )}
    </div>
  );

  return createPortal(
    <div onClick={onClose} style={{ position: "fixed", inset: 0, zIndex: 5000, background: "rgba(0,0,0,0.55)", display: "flex", alignItems: "center", justifyContent: "center", padding: narrow ? 4 : 16 }}>
      <div
        onClick={(e) => e.stopPropagation()}
        style={{ width: "min(1200px, 100%)", height: narrow ? "94vh" : "86vh", display: "flex", flexDirection: "column", background: "var(--bg-modal)", border: "1px solid var(--border)", borderRadius: 8, boxShadow: "0 12px 40px rgba(0,0,0,0.45)", overflow: "hidden", color: "var(--text-primary)" }}
      >
        <form
          onSubmit={(e) => { e.preventDefault(); void loadDir(input.trim()); }}
          style={{ display: "flex", alignItems: "center", gap: 6, padding: "8px 10px", borderBottom: "1px solid var(--bg-hover)" }}
        >
          <span style={{ fontSize: 13, fontWeight: 600, flexShrink: 0 }}>👁 Viewer</span>
          <input
            value={input}
            onChange={(e) => setInput(e.target.value)}
            placeholder="/tmp/… — image/video/text file or folder (relative = session dir)"
            spellCheck={false}
            style={{ flex: 1, minWidth: 0, fontSize: 12, fontFamily: "monospace", padding: "4px 8px", background: "var(--bg-base)", color: "var(--text-primary)", border: "1px solid var(--border)", borderRadius: 4 }}
          />
          <button type="submit" style={btn} disabled={loading}>{loading ? "…" : "Open"}</button>
          <div style={{ position: "relative", flexShrink: 0 }}>
            <button type="button" style={btn} title="Pinned & recent folders" onClick={() => setPlacesOpen((v) => !v)}>★ ▾</button>
            {placesOpen && (
              <>
                <div onClick={() => setPlacesOpen(false)} style={{ position: "fixed", inset: 0, zIndex: 1 }} />
                <div style={{ position: "absolute", right: 0, top: "calc(100% + 4px)", zIndex: 2, minWidth: 260, maxWidth: "70vw", background: "var(--bg-modal)", border: "1px solid var(--border)", borderRadius: 6, boxShadow: "0 8px 24px rgba(0,0,0,0.4)", padding: "4px 0", fontSize: 12 }}>
                  {dir && (
                    <PlaceItem label={pins.includes(dir.path) ? `☆ Unpin ${dir.path}` : `★ Pin ${dir.path}`} onClick={() => togglePin(dir.path)} />
                  )}
                  <div style={placesHead}>Pinned</div>
                  {pins.length === 0 && <div style={{ padding: "2px 12px", color: "var(--text-faint)", fontSize: 11 }}>Nothing pinned yet</div>}
                  {pins.map((p) => (
                    <PlaceItem key={"pin:" + p} label={p} mono onClick={() => { setPlacesOpen(false); setFile(null); void loadDir(p); }} onRemove={() => togglePin(p)} />
                  ))}
                  <div style={placesHead}>Recent</div>
                  {recentDirs.filter((p) => !pins.includes(p)).map((p) => (
                    <PlaceItem key={"rec:" + p} label={p} mono onClick={() => { setPlacesOpen(false); setFile(null); void loadDir(p); }} />
                  ))}
                </div>
              </>
            )}
          </div>
          <button type="button" style={btn} title="Reload folder" onClick={() => dir && void loadDir(dir.path, file?.path)}>↻</button>
          <button type="button" onClick={onClose} title="Close (Esc)" style={{ background: "none", border: "none", color: "var(--text-muted)", fontSize: 16, cursor: "pointer", padding: "0 4px" }}>✕</button>
        </form>
        {error && <div style={{ padding: "6px 12px", color: "var(--accent-red)", fontSize: 12, borderBottom: "1px solid var(--bg-hover)" }}>{error}</div>}
        <div style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: narrow ? "column" : "row" }}>
          {list}
          {preview}
        </div>
      </div>
    </div>,
    document.body,
  );
}

const placesHead: React.CSSProperties = { padding: "6px 12px 2px", fontSize: 10, color: "var(--text-faint)", textTransform: "uppercase", letterSpacing: "0.05em" };

function PlaceItem({ label, mono, onClick, onRemove }: { label: string; mono?: boolean; onClick: () => void; onRemove?: () => void }) {
  return (
    <div
      onClick={onClick}
      title={label}
      style={{ display: "flex", alignItems: "center", gap: 6, padding: "3px 12px", cursor: "pointer", color: "var(--text-primary)" }}
      onMouseEnter={(e) => { e.currentTarget.style.background = "var(--bg-hover)"; }}
      onMouseLeave={(e) => { e.currentTarget.style.background = "transparent"; }}
    >
      <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", fontFamily: mono ? "monospace" : undefined }}>{label}</span>
      {onRemove && (
        <button type="button" title="Unpin" onClick={(e) => { e.stopPropagation(); onRemove(); }}
          style={{ background: "none", border: "none", color: "var(--text-faint)", cursor: "pointer", fontSize: 11, padding: 0 }}>✕</button>
      )}
    </div>
  );
}

function Row({ icon, name, sub, title, active, onClick }: { icon: string; name: string; sub: string; title?: string; active: boolean; onClick: () => void }) {
  return (
    <div
      onClick={onClick}
      title={title}
      style={{ display: "flex", alignItems: "center", gap: 7, padding: "4px 10px", cursor: "pointer", background: active ? "var(--bg-hover)" : undefined, borderLeft: `2px solid ${active ? "var(--accent-blue, #4a90e2)" : "transparent"}` }}
    >
      <span style={{ width: 16, textAlign: "center", flexShrink: 0 }}>{icon}</span>
      <div style={{ minWidth: 0, flex: 1 }}>
        <div style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", color: active ? "var(--text-bright)" : "var(--text-primary)" }}>{name}</div>
        <div style={{ fontSize: 10, color: "var(--text-faint)" }}>{sub}</div>
      </div>
    </div>
  );
}

// Same rendering as a file opened in the FILES pane (highlighted code,
// markdown / HTML / JSONL / CSV previews), via the FileData endpoint.
function TextView({ sessionId, path }: { sessionId: string; path: string }) {
  const [data, setData] = useState<FileData | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    getMediaViewFile(sessionId, path).then((d) => live && setData(d), (e) => live && setErr(e instanceof Error ? e.message : String(e)));
    return () => { live = false; };
  }, [sessionId, path]);
  const load = useCallback((p: string) => getMediaViewText(sessionId, p).then((r) => r.text), [sessionId]);
  if (err) return <div style={{ padding: 12, color: "var(--accent-red)", fontSize: 12 }}>{err}</div>;
  if (!data) return <div style={{ padding: 12, color: "var(--text-faint)", fontSize: 12 }}>Loading…</div>;
  return <ExternalTextView data={data} path={path} load={load} />;
}
