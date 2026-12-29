import { Children, useCallback, useEffect, useRef, useState } from "react";
import { useTermKeys } from "./termKeys";

// ── Terminal assistive keys bar ─────────────────────────────────────────────
// On-screen helper keys for touch devices (tablets / phones) whose soft
// keyboards can't easily produce ESC, Tab, Ctrl-combos, arrows, or shell
// symbols like | ~ \ etc. Sends raw byte sequences straight to the PTY via the
// `sendKey` callback (which the parent wires to TerminalPane's sendRawRef →
// ws.sendInput). Shared by the desktop Term panel and the mobile shell so both
// stay in sync from one source of truth.

const NAV_KEYS = [
  { label: "ESC", seq: "\x1b", title: "Escape" },
  { label: "TAB", seq: "\t", title: "Tab" },
  { label: "←", seq: "\x1b[D", title: "Arrow Left" },
  { label: "↑", seq: "\x1b[A", title: "Arrow Up" },
  { label: "↓", seq: "\x1b[B", title: "Arrow Down" },
  { label: "→", seq: "\x1b[C", title: "Arrow Right" },
];

// Ctrl+letter combos encode as the control character (letter code − 64): C→\x03.
// Which Ctrl letters / symbols show is per-user config (see termKeys.tsx).

// ── Key grid (tap-vs-slide aware) ────────────────────────────────────────────
// Keys fire on pointerup, and only when the finger barely moved and the
// browser did not take the gesture over (pointercancel), so a finger that
// slides off a key never sends it. pointerdown is still preventDefault-ed so
// the terminal keeps focus and the soft keyboard stays up.

const TAP_SLOP = 10; // px of movement still counted as a tap

export function TapKey({
  onTap, title, style, children,
}: {
  onTap: () => void;
  title?: string;
  style?: React.CSSProperties;
  children: React.ReactNode;
}) {
  const start = useRef<{ x: number; y: number; id: number } | null>(null);
  return (
    <button
      title={title}
      onPointerDown={(e) => {
        e.preventDefault();
        start.current = { x: e.clientX, y: e.clientY, id: e.pointerId };
      }}
      onPointerMove={(e) => {
        const s = start.current;
        if (s && s.id === e.pointerId && Math.hypot(e.clientX - s.x, e.clientY - s.y) > TAP_SLOP) start.current = null;
      }}
      onPointerUp={(e) => {
        const s = start.current;
        start.current = null;
        if (s && s.id === e.pointerId && Math.hypot(e.clientX - s.x, e.clientY - s.y) <= TAP_SLOP) onTap();
      }}
      onPointerCancel={() => { start.current = null; }}
      onContextMenu={(e) => e.preventDefault()}
      style={style}
    >{children}</button>
  );
}

/** Wrapping key grid: every key stays visible (no horizontal swiping, which
 *  was easy to turn into an accidental tap). Columns are balanced across rows
 *  — e.g. 10 keys that don't fit one row become 5 + 5, not 9 + 1. */
export function KeyGrid({
  children, minKeyWidth, borderTop,
}: {
  children: React.ReactNode;
  minKeyWidth: number;
  borderTop?: boolean;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const measure = useCallback(() => { if (ref.current) setWidth(ref.current.clientWidth); }, []);
  useEffect(() => {
    measure();
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [measure]);
  const n = Children.count(children);
  const maxCols = Math.max(1, Math.floor((width || 360) / minKeyWidth));
  const rows = Math.max(1, Math.ceil(n / maxCols));
  const cols = Math.max(1, Math.ceil(n / rows));
  return (
    <div
      ref={ref}
      style={{
        display: "grid", gridTemplateColumns: `repeat(${cols}, 1fr)`,
        borderTop: borderTop ? "1px solid var(--border-subtle)" : undefined,
      }}
    >{children}</div>
  );
}

/** Style for one key cell inside a KeyGrid. */
export function rowKeyStyle(height: number): React.CSSProperties {
  return {
    height, minWidth: 0,
    background: "transparent", border: "none",
    borderRight: "1px solid var(--border-subtle)",
    borderBottom: "1px solid var(--border-subtle)",
    cursor: "pointer", userSelect: "none", WebkitUserSelect: "none",
    WebkitTouchCallout: "none",
    display: "flex", flexDirection: "column",
    alignItems: "center", justifyContent: "center", gap: 1, padding: 0,
  } as React.CSSProperties;
}

export function CtrlKeyLabel({ letter, desc, size = 13 }: { letter: string; desc: string; size?: number }) {
  return (
    <>
      <span style={{ fontSize: size, fontFamily: "monospace", fontWeight: 700, color: "var(--accent-blue)", lineHeight: 1 }}>^{letter}</span>
      <span style={{ fontSize: 9, color: "var(--text-muted)", lineHeight: 1, letterSpacing: 0.3 }}>{desc}</span>
    </>
  );
}

const arrowLabels = "←↑↓→";

export function TermKeysBar({ sendKey }: { sendKey: (seq: string) => void }) {
  // Only one expandable row open at a time (ctrl-combos vs symbols).
  const [expanded, setExpanded] = useState<"none" | "ctrl" | "sym">("none");
  const { ctrl: ctrlKeys, sym: symKeys } = useTermKeys();

  const sendCtrl = (letter: string) => {
    sendKey(String.fromCharCode(letter.charCodeAt(0) - 64));
    setExpanded("none");
  };

  const btnBase: React.CSSProperties = {
    flex: 1, height: 40, background: "transparent", border: "none",
    borderRight: "1px solid var(--border-subtle)", color: "var(--text-primary)",
    fontSize: 13, fontFamily: "monospace", fontWeight: 600,
    cursor: "pointer", padding: 0, userSelect: "none",
  };
  const toggleStyle = (on: boolean): React.CSSProperties => ({
    ...btnBase,
    background: on ? "color-mix(in srgb, var(--accent-blue) 20%, var(--bg-base))" : "transparent",
    color: on ? "var(--accent-blue)" : "var(--text-secondary)",
    letterSpacing: 0.5,
  });

  return (
    <div style={{ flexShrink: 0, background: "var(--bg-surface)", borderTop: "1px solid var(--border)" }}>
      {/* Primary row: modifier toggles + nav keys */}
      <div style={{ display: "flex", borderBottom: "1px solid var(--border-subtle)" }}>
        <button
          title="Ctrl modifier — tap, then tap a letter"
          onPointerDown={(e) => { e.preventDefault(); setExpanded(v => v === "ctrl" ? "none" : "ctrl"); }}
          style={toggleStyle(expanded === "ctrl")}
        >CTRL</button>
        <button
          title="Symbols — | ~ \\ / etc."
          onPointerDown={(e) => { e.preventDefault(); setExpanded(v => v === "sym" ? "none" : "sym"); }}
          style={toggleStyle(expanded === "sym")}
        >SYM</button>
        {NAV_KEYS.map((k) => {
          const isArrow = k.label.length === 1 && arrowLabels.includes(k.label);
          return (
            <button
              key={k.label}
              title={k.title}
              onPointerDown={(e) => { e.preventDefault(); sendKey(k.seq); }}
              style={{ ...btnBase, fontSize: isArrow ? 18 : 13 }}
            >{k.label}</button>
          );
        })}
      </div>

      {/* Expandable: Ctrl+letter combos */}
      {expanded === "ctrl" && (
        <KeyGrid minKeyWidth={44}>
          {ctrlKeys.map(({ letter, desc, title }) => (
            <TapKey key={letter} title={title} onTap={() => sendCtrl(letter)} style={rowKeyStyle(40)}>
              <CtrlKeyLabel letter={letter} desc={desc} />
            </TapKey>
          ))}
        </KeyGrid>
      )}

      {/* Expandable: shell symbols */}
      {expanded === "sym" && (
        <KeyGrid minKeyWidth={44}>
          {symKeys.map((s) => (
            <TapKey
              key={s}
              title={s}
              onTap={() => sendKey(s)}
              style={{ ...rowKeyStyle(40), color: "var(--text-primary)", fontSize: 16, fontFamily: "monospace", fontWeight: 600 }}
            >{s}</TapKey>
          ))}
        </KeyGrid>
      )}
    </div>
  );
}
