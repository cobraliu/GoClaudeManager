// Per-user on-screen terminal helper keys (the Ctrl / SYM rows of the TUI and
// Terminal key bars). Stored server-side under the user's account
// (GET/PUT/DELETE /api/auth/me/term-keys) so desktop + mobile share one layout.
import { useEffect, useState } from "react";
import { getTermKeys, putTermKeys, resetTermKeys, type TermKeysConfig } from "../api/sessionApi";
import { showToast, errText } from "./toast";

export interface CtrlKeyDef { letter: string; desc: string; title: string }

// Every Ctrl+letter, with a short label for the key cap and a longer tooltip.
// Descriptions name the most common shell / TUI meaning.
const CTRL_INFO: Record<string, [string, string]> = {
  A: ["home", "Beginning of line (tmux/screen prefix)"],
  B: ["back", "Back one char (tmux prefix)"],
  C: ["int", "Interrupt"],
  D: ["eof", "EOF / logout"],
  E: ["end", "End of line"],
  F: ["fwd", "Forward one char"],
  G: ["bell", "Abort (emacs) / bell"],
  H: ["bksp", "Backspace"],
  I: ["tab", "Tab"],
  J: ["lf", "Line feed / newline"],
  K: ["kill→", "Kill to end of line"],
  L: ["clr", "Clear screen"],
  M: ["cr", "Carriage return / Enter"],
  N: ["next", "Next history entry"],
  O: ["oper", "Operate-and-get-next / open (nano: save)"],
  P: ["prev", "Previous history entry"],
  Q: ["xon", "Resume output (XON)"],
  R: ["hist", "Reverse history search"],
  S: ["xoff", "Pause output (XOFF) / forward search"],
  T: ["swap", "Transpose chars (claude: toggle todos)"],
  U: ["kill", "Kill line"],
  V: ["lit", "Insert next char literally"],
  W: ["back", "Delete word back"],
  X: ["x", "nano exit / emacs prefix / cut"],
  Y: ["yank", "Yank (paste killed text)"],
  Z: ["sus", "Suspend"],
};

export const ALL_CTRL_LETTERS = Object.keys(CTRL_INFO);

export function ctrlDef(letter: string): CtrlKeyDef {
  const [desc, t] = CTRL_INFO[letter] ?? ["", ""];
  return { letter, desc, title: `Ctrl+${letter} — ${t}` };
}

// Fallback until the server answers (mirrors config.DefaultTermKeys).
export const DEFAULT_TERM_KEYS: TermKeysConfig = {
  ctrl: ["C", "D", "Z", "X", "L", "A", "E", "U", "W", "R"],
  sym: ["|", "~", "`", "\\", "/", "-", "_", "*", "&", "$", "#", "{", "}", "[", "]", "<", ">", ";", '"', "'"],
};

let cache: TermKeysConfig | null = null;
let loaded = false;
const subs = new Set<(k: TermKeysConfig) => void>();

function publish(k: TermKeysConfig) {
  cache = k;
  subs.forEach((fn) => fn(k));
}

function refresh() {
  getTermKeys().then((k) => { loaded = true; publish(k); }).catch(() => { /* keep defaults */ });
}

/** The user's helper-key layout (defaults until loaded). */
export function useTermKeys(): { ctrl: CtrlKeyDef[]; sym: string[] } {
  const [k, setK] = useState<TermKeysConfig>(cache ?? DEFAULT_TERM_KEYS);
  useEffect(() => {
    subs.add(setK);
    if (!loaded) refresh();
    return () => { subs.delete(setK); };
  }, []);
  return { ctrl: k.ctrl.filter((l) => l in CTRL_INFO).map(ctrlDef), sym: k.sym };
}

/* ─── User Config editor ─── */

const chip = (on: boolean): React.CSSProperties => ({
  minWidth: 44, padding: "4px 6px", borderRadius: 5, cursor: "pointer",
  border: `1px solid ${on ? "var(--accent-blue)" : "var(--border)"}`,
  background: on ? "rgba(88,166,255,0.12)" : "var(--bg-surface)",
  color: on ? "var(--accent-blue)" : "var(--text-muted)",
  display: "flex", flexDirection: "column", alignItems: "center", gap: 1,
  fontFamily: "monospace",
});

const smallBtn: React.CSSProperties = { fontSize: 11, padding: "2px 6px", background: "var(--bg-hover)", color: "var(--text-secondary)" };

export function TermKeysEditor() {
  const [ctrl, setCtrl] = useState<string[] | null>(null);
  const [symText, setSymText] = useState("");
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);

  const apply = (k: TermKeysConfig) => { setCtrl(k.ctrl); setSymText(k.sym.join(" ")); setDirty(false); };

  useEffect(() => {
    getTermKeys().then((k) => { loaded = true; publish(k); apply(k); })
      .catch((e) => { apply(cache ?? DEFAULT_TERM_KEYS); showToast(errText(e), "error"); });
  }, []);

  if (!ctrl) return <div style={{ fontSize: 12, color: "var(--text-muted)" }}>Loading…</div>;

  const toggle = (l: string) => {
    setCtrl(ctrl.includes(l) ? ctrl.filter((x) => x !== l) : [...ctrl, l]);
    setDirty(true);
  };
  const move = (i: number, d: number) => {
    const j = i + d;
    if (j < 0 || j >= ctrl.length) return;
    const next = ctrl.slice();
    [next[i], next[j]] = [next[j], next[i]];
    setCtrl(next); setDirty(true);
  };
  // Symbols are whitespace-separated so multi-char entries ("&&", "||") work.
  const symList = symText.split(/\s+/).filter(Boolean);

  const save = async () => {
    setSaving(true);
    try {
      const k = await putTermKeys({ ctrl, sym: symList });
      publish(k); apply(k);
      showToast("快捷键配置已保存", "success");
    } catch (e) {
      showToast(errText(e), "error");
    } finally {
      setSaving(false);
    }
  };
  const reset = async () => {
    setSaving(true);
    try {
      const k = await resetTermKeys();
      publish(k); apply(k);
      showToast("已恢复默认快捷键", "success");
    } catch (e) {
      showToast(errText(e), "error");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 10 }}>
      <div style={{ fontSize: 11, color: "var(--text-secondary)" }}>Ctrl 行 — 点选要显示的组合键</div>
      <div style={{ display: "flex", flexWrap: "wrap", gap: 5 }}>
        {ALL_CTRL_LETTERS.map((l) => {
          const d = ctrlDef(l);
          const on = ctrl.includes(l);
          return (
            <button key={l} title={d.title} onClick={() => toggle(l)} style={chip(on)}>
              <span style={{ fontSize: 12, fontWeight: 700 }}>^{l}</span>
              <span style={{ fontSize: 9 }}>{d.desc}</span>
            </button>
          );
        })}
      </div>

      <div style={{ fontSize: 11, color: "var(--text-secondary)" }}>
        显示顺序（{ctrl.length} 个，放不下一排时自动分多排）
      </div>
      {ctrl.length === 0 ? (
        <div style={{ fontSize: 11, color: "var(--text-faint)" }}>未选择 — Ctrl 行将为空</div>
      ) : (
        <div style={{ display: "flex", flexWrap: "wrap", gap: 5 }}>
          {ctrl.map((l, i) => (
            <span key={l} style={{ display: "inline-flex", alignItems: "center", gap: 2, border: "1px solid var(--border)", borderRadius: 5, padding: "2px 3px", background: "var(--bg-surface)" }}>
              <button title="左移" disabled={i === 0} onClick={() => move(i, -1)} style={smallBtn}>‹</button>
              <span style={{ fontFamily: "monospace", fontSize: 12, fontWeight: 700, color: "var(--accent-blue)", padding: "0 3px" }}>^{l}</span>
              <button title="右移" disabled={i === ctrl.length - 1} onClick={() => move(i, 1)} style={smallBtn}>›</button>
            </span>
          ))}
        </div>
      )}

      <label style={{ display: "flex", flexDirection: "column", gap: 4 }}>
        <span style={{ fontSize: 11, color: "var(--text-secondary)" }}>SYM 行 — 用空格分隔，可写多字符（如 &amp;&amp; ||）</span>
        <input
          value={symText}
          onChange={(e) => { setSymText(e.target.value); setDirty(true); }}
          spellCheck={false}
          style={{ padding: "6px 8px", fontSize: 13, fontFamily: "monospace", background: "var(--bg-surface)", border: "1px solid var(--border)", borderRadius: 5, color: "var(--text-body)" }}
        />
        <span style={{ fontSize: 10, color: "var(--text-faint)" }}>{symList.length} 个</span>
      </label>

      <div style={{ display: "flex", gap: 8 }}>
        <button onClick={reset} disabled={saving} style={{ fontSize: 12, padding: "5px 12px", background: "var(--bg-hover)", color: "var(--text-body)" }}>恢复默认</button>
        <button
          onClick={save} disabled={saving || !dirty}
          style={{ fontSize: 12, padding: "5px 14px", background: dirty ? "var(--accent-blue)" : "var(--text-faintest)", color: "#fff", marginLeft: "auto" }}
        >{saving ? "Saving…" : "Save"}</button>
      </div>
    </div>
  );
}
