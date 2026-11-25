import { useEffect, useState } from "react";
import type { SessionMeta } from "../api/sessionApi";
import { ConversationPane } from "./ConversationPane";
import { CodePane, FileViewerPane } from "./CodePane";

// Admin console: a read-only look into any user's session — the whole
// conversation (tool calls, thinking, sub-agents) and the files it produced in
// its working directory. Nothing here can change the session: the panes run in
// their read-only modes, and the server only lets an admin *read* sessions it
// doesn't own (see isAdminReadRequest).

type View = "both" | "chat" | "files";

const WIDE = 1100;
const NARROW = 768;

export function AdminSessionViewer({ session: s, onClose }: { session: SessionMeta; onClose: () => void }) {
  const [wide, setWide] = useState(() => window.innerWidth >= WIDE);
  const [narrow, setNarrow] = useState(() => window.innerWidth < NARROW);
  const [view, setView] = useState<View>(() => (window.innerWidth >= WIDE ? "both" : "chat"));

  useEffect(() => {
    const onResize = () => { setWide(window.innerWidth >= WIDE); setNarrow(window.innerWidth < NARROW); };
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);
  // "Both" needs room; on a narrow screen fall back to one pane at a time.
  const effective: View = view === "both" && !wide ? "chat" : view;

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      const t = e.target as HTMLElement | null;
      if (t && (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.isContentEditable)) return;
      onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const tabs: { v: View; label: string }[] = [
    ...(wide ? [{ v: "both" as View, label: "Both" }] : []),
    { v: "chat", label: "Conversation" },
    { v: "files", label: "Files" },
  ];

  return (
    <div style={{ position: "fixed", inset: 0, zIndex: 1000, display: "flex", flexDirection: "column", background: "var(--bg-page)" }}>
      <div style={{
        display: "flex", alignItems: "center", gap: 8, padding: "6px 12px", flexShrink: 0, flexWrap: "wrap",
        borderBottom: "1px solid var(--border)", background: "var(--bg-surface)", minWidth: 0,
      }}>
        <span title="Viewing another user's session: nothing can be changed from here" style={{
          fontSize: 10, fontWeight: 700, letterSpacing: 0.5, padding: "2px 6px", borderRadius: 3,
          color: "#fff", background: "#b45309", flexShrink: 0,
        }}>READ-ONLY</span>
        <span style={{ fontSize: 11, background: "var(--text-faintest)", padding: "1px 6px", borderRadius: 3, color: "var(--text-secondary)", flexShrink: 0 }}>{s.owner_id}</span>
        <strong style={{ fontSize: 13, color: "var(--text-bright)", flexShrink: 0 }}>{s.project}</strong>
        <span style={{ fontSize: 10, color: "var(--text-muted)", textTransform: "uppercase", flexShrink: 0 }}>{s.tool} · {s.status}</span>
        {s.claude_title && (
          <span style={{ fontSize: 12, color: "var(--text-muted)", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", minWidth: 0, flex: "0 1 auto" }}>{s.claude_title}</span>
        )}
        <span title={s.cwd} style={{ fontSize: 11, fontFamily: "monospace", color: "var(--text-faint)", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap", minWidth: 0, flex: "1 1 120px" }}>{s.cwd}</span>
        <div style={{ display: "flex", gap: 2, marginLeft: "auto", flexShrink: 0 }}>
          {tabs.map((t) => (
            <button key={t.v} onClick={() => setView(t.v)} style={{
              fontSize: 11, padding: "3px 10px", borderRadius: 3, border: "none", cursor: "pointer",
              background: effective === t.v ? "var(--accent-blue)" : "var(--btn-icon-bg)",
              color: effective === t.v ? "#fff" : "var(--text-secondary)",
            }}>{t.label}</button>
          ))}
        </div>
        <button onClick={onClose} title="Close (Esc)" style={{
          fontSize: 14, lineHeight: 1, padding: "3px 8px", border: "none", borderRadius: 3, cursor: "pointer",
          background: "transparent", color: "var(--text-muted)", flexShrink: 0,
        }}>✕</button>
      </div>

      <div style={{ flex: 1, minHeight: 0, display: "flex" }}>
        {effective !== "files" && (
          <div style={{
            flex: effective === "both" ? "1 1 0" : 1, minWidth: 0, display: "flex", flexDirection: "column",
            borderRight: effective === "both" ? "1px solid var(--border)" : "none",
          }}>
            <ConversationPane
              key={s.id}
              sessionId={s.id}
              projectName={s.project}
              sessionName={s.name}
              tool={s.tool}
              codexTransport={s.codex_transport}
              isStreaming={s.is_streaming}
              readOnly
            />
          </div>
        )}
        {effective !== "chat" && (
          <div style={{ flex: effective === "both" ? "1.25 1 0" : 1, minWidth: 0, display: "flex", flexDirection: "column" }}>
            <ReadOnlyFiles sessionId={s.id} narrow={narrow} />
          </div>
        )}
      </div>
    </div>
  );
}

type Sel = { path: string; viewMode: "full" | "diff" | "split"; v: number };

// File tree (+ changes / commits) on the left, the regular file viewer on the
// right — both read-only. On a phone the viewer replaces the tree while a file
// is open, with a back button.
function ReadOnlyFiles({ sessionId, narrow }: { sessionId: string; narrow: boolean }) {
  const [sel, setSel] = useState<Sel | null>(null);
  const tree = (
    <CodePane
      sessionId={sessionId}
      readOnly
      selectedPathExternal={sel?.path ?? null}
      onFileSelect={(path, viewMode) => setSel({ path, viewMode, v: Date.now() })}
    />
  );
  const viewer = sel && (
    <FileViewerPane key={sel.path + sel.v} sessionId={sessionId} path={sel.path} viewMode={sel.viewMode} noDiff={sel.viewMode === "full"} readOnly />
  );

  if (narrow) {
    return (
      <div style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>
        {/* Kept mounted (hidden) while a file is open so the tree keeps its
            expanded folders and scroll position for "back". */}
        <div style={{ flex: 1, minHeight: 0, display: sel ? "none" : "flex", flexDirection: "column" }}>{tree}</div>
        {sel && (
          <>
            <button onClick={() => setSel(null)} style={{
              flexShrink: 0, textAlign: "left", padding: "6px 12px", fontSize: 13, border: "none", cursor: "pointer",
              borderBottom: "1px solid var(--border)", background: "var(--bg-surface)", color: "var(--accent-blue)",
            }}>‹ Files</button>
            <div style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column" }}>{viewer}</div>
          </>
        )}
      </div>
    );
  }
  return (
    <div style={{ flex: 1, minHeight: 0, display: "flex" }}>
      <div style={{ width: 280, flexShrink: 0, display: "flex", flexDirection: "column", borderRight: "1px solid var(--border)", minHeight: 0 }}>{tree}</div>
      <div style={{ flex: 1, minWidth: 0, display: "flex", flexDirection: "column" }}>
        {viewer ?? (
          <div style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center", color: "var(--text-faint)", fontSize: 13 }}>
            Select a file
          </div>
        )}
      </div>
    </div>
  );
}
