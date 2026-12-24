// Per-user Schedule Command presets ("常用 schedule"). Stored server-side under
// the user's account (GET/PUT /api/auth/me/schedule-presets) so they follow
// the user across browsers / mobile. Shared by the PC ScheduleForm, the mobile
// schedule panel and the User Config editor.
import { useEffect, useState } from "react";
import { getSchedulePresets, putSchedulePresets, type SchedulePreset } from "../api/sessionApi";
import { showToast, errText } from "./toast";

export type { SchedulePreset };

// Module-level cache + subscribers so every open form sees edits immediately.
let cache: SchedulePreset[] | null = null;
let inflight: Promise<SchedulePreset[]> | null = null;
const subs = new Set<(p: SchedulePreset[]) => void>();

function publish(p: SchedulePreset[]) {
  cache = p;
  subs.forEach((fn) => fn(p));
}

function load(force = false): Promise<SchedulePreset[]> {
  if (cache && !force) return Promise.resolve(cache);
  if (!inflight) {
    inflight = getSchedulePresets()
      .then((p) => { publish(p ?? []); return cache!; })
      .finally(() => { inflight = null; });
  }
  return inflight;
}

export async function saveSchedulePresets(p: SchedulePreset[]): Promise<SchedulePreset[]> {
  const saved = await putSchedulePresets(p);
  publish(saved);
  return saved;
}

/** Append one preset to the user's list (used by "save as preset"). */
export async function addSchedulePreset(p: SchedulePreset): Promise<void> {
  const cur = await load();
  await saveSchedulePresets([...cur, p]);
}

export function useSchedulePresets(): SchedulePreset[] | null {
  const [p, setP] = useState<SchedulePreset[] | null>(cache);
  useEffect(() => {
    subs.add(setP);
    // Refresh on mount so edits from another device show up.
    load(true).catch(() => { /* chips just stay hidden */ });
    return () => { subs.delete(setP); };
  }, []);
  return p;
}

/** Compact human interval: 90 → "1m30s", 7200 → "2h". */
export function fmtInterval(sec: number): string {
  if (sec < 60) return `${sec}s`;
  if (sec < 3600) { const m = Math.floor(sec / 60), s = sec % 60; return s ? `${m}m${s}s` : `${m}m`; }
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60);
  return m ? `${h}h${m}m` : `${h}h`;
}

export function describePreset(p: SchedulePreset): string {
  const when = p.loop_seconds > 0
    ? (p.loop_seconds === p.delay_seconds ? `every ${fmtInterval(p.loop_seconds)}` : `after ${fmtInterval(p.delay_seconds)}, then every ${fmtInterval(p.loop_seconds)}`)
    : `once after ${fmtInterval(p.delay_seconds)}`;
  return `${when} → ${p.command}`;
}

/** Quick-pick chips shown at the top of a schedule form. */
export function PresetChips({ onPick, big }: { onPick: (p: SchedulePreset) => void; big?: boolean }) {
  const presets = useSchedulePresets();
  if (!presets || presets.length === 0) return null;
  return (
    <div style={{ display: "flex", flexWrap: "wrap", gap: big ? 8 : 6, alignItems: "center" }}>
      <span style={{ fontSize: big ? 12 : 11, color: "var(--text-faint)" }}>常用</span>
      {presets.map((p, i) => (
        <button
          key={i}
          type="button"
          title={describePreset(p) + "\n(click to fill the form)"}
          onClick={() => onPick(p)}
          style={{
            background: p.loop_seconds > 0 ? "rgba(124,58,237,0.14)" : "var(--bg-hover)",
            border: `1px solid ${p.loop_seconds > 0 ? "#7c3aed" : "var(--text-faintest)"}`,
            color: "var(--text-body)",
            borderRadius: 12,
            fontSize: big ? 13 : 11,
            padding: big ? "5px 12px" : "2px 9px",
            cursor: "pointer",
            maxWidth: 220, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap",
          }}
        >
          {p.loop_seconds > 0 && <span style={{ color: "#a78bfa" }}>↻ </span>}{p.label}
          <span style={{ color: "var(--text-faint)", marginLeft: 5 }}>
            {fmtInterval(p.loop_seconds > 0 ? p.loop_seconds : p.delay_seconds)}
          </span>
        </button>
      ))}
    </div>
  );
}

/** Split seconds into the largest whole unit, for the form's value+unit inputs. */
export function splitSeconds(sec: number): { value: string; unit: "seconds" | "minutes" | "hours" } {
  if (sec >= 3600 && sec % 3600 === 0) return { value: String(sec / 3600), unit: "hours" };
  if (sec >= 60 && sec % 60 === 0) return { value: String(sec / 60), unit: "minutes" };
  return { value: String(sec), unit: "seconds" };
}

/* ─── User Config editor ─── */

type Unit = "seconds" | "minutes" | "hours";
const UNIT_SECS: Record<Unit, number> = { seconds: 1, minutes: 60, hours: 3600 };
interface Row { label: string; command: string; dv: string; du: Unit; loop: boolean; lv: string; lu: Unit }

function toRow(p: SchedulePreset): Row {
  const d = splitSeconds(p.delay_seconds);
  const l = splitSeconds(p.loop_seconds > 0 ? p.loop_seconds : p.delay_seconds);
  return { label: p.label, command: p.command, dv: d.value, du: d.unit, loop: p.loop_seconds > 0, lv: l.value, lu: l.unit };
}

function secs(v: string, u: Unit): number {
  return Math.max(1, parseInt(v, 10) || 1) * UNIT_SECS[u];
}

const inp: React.CSSProperties = {
  padding: "5px 7px", fontSize: 12,
  background: "var(--bg-surface)", border: "1px solid var(--border)",
  borderRadius: 5, color: "var(--text-body)",
};

export function SchedulePresetsEditor() {
  const [rows, setRows] = useState<Row[] | null>(null);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    load(true).then((p) => setRows(p.map(toRow))).catch((e) => { setRows([]); showToast(errText(e), "error"); });
  }, []);

  if (!rows) return <div style={{ fontSize: 12, color: "var(--text-muted)" }}>Loading…</div>;

  const edit = (i: number, patch: Partial<Row>) => {
    setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
    setDirty(true);
  };
  const move = (i: number, d: number) => {
    const j = i + d;
    if (j < 0 || j >= rows.length) return;
    const next = rows.slice();
    [next[i], next[j]] = [next[j], next[i]];
    setRows(next); setDirty(true);
  };
  const remove = (i: number) => { setRows(rows.filter((_, j) => j !== i)); setDirty(true); };
  const add = () => {
    setRows([...rows, { label: "", command: "", dv: "1", du: "hours", loop: true, lv: "1", lu: "hours" }]);
    setDirty(true);
  };

  const save = async () => {
    const bad = rows.findIndex((r) => !r.command.trim());
    if (bad >= 0) { showToast(`第 ${bad + 1} 条的发送内容为空`, "error"); return; }
    setSaving(true);
    try {
      const saved = await saveSchedulePresets(rows.map((r) => ({
        label: r.label.trim(),
        command: r.command.trim(),
        delay_seconds: secs(r.dv, r.du),
        loop_seconds: r.loop ? secs(r.lv, r.lu) : 0,
      })));
      setRows(saved.map(toRow));
      setDirty(false);
      showToast("常用 schedule 已保存", "success");
    } catch (e) {
      showToast(errText(e), "error");
    } finally {
      setSaving(false);
    }
  };

  const unitSel = (v: Unit, on: (u: Unit) => void) => (
    <select value={v} onChange={(e) => on(e.target.value as Unit)} style={{ ...inp, padding: "5px 4px", cursor: "pointer" }}>
      <option value="seconds">sec</option>
      <option value="minutes">min</option>
      <option value="hours">hour</option>
    </select>
  );

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
      {rows.length === 0 && (
        <div style={{ fontSize: 12, color: "var(--text-faint)" }}>还没有常用 schedule。点 “+ 添加” 新建。</div>
      )}
      {rows.map((r, i) => (
        <div key={i} style={{
          display: "flex", flexDirection: "column", gap: 6, padding: 8,
          border: `1px solid ${r.loop ? "#7c3aed" : "var(--border)"}`, borderRadius: 6,
          background: r.loop ? "rgba(124,58,237,0.06)" : "var(--bg-surface)",
        }}>
          <div style={{ display: "flex", gap: 6, alignItems: "center" }}>
            <input
              placeholder="名称（可选）" value={r.label}
              onChange={(e) => edit(i, { label: e.target.value })}
              style={{ ...inp, width: 130 }}
            />
            <input
              placeholder="发送内容，如：继续" value={r.command}
              onChange={(e) => edit(i, { command: e.target.value })}
              style={{ ...inp, flex: 1, minWidth: 0 }}
            />
            <button title="上移" disabled={i === 0} onClick={() => move(i, -1)} style={{ fontSize: 11, padding: "3px 6px", background: "var(--bg-hover)", color: "var(--text-secondary)" }}>↑</button>
            <button title="下移" disabled={i === rows.length - 1} onClick={() => move(i, 1)} style={{ fontSize: 11, padding: "3px 6px", background: "var(--bg-hover)", color: "var(--text-secondary)" }}>↓</button>
            <button title="删除" onClick={() => remove(i)} style={{ fontSize: 11, padding: "3px 7px", background: "var(--bg-hover)", color: "var(--accent-red)" }}>✕</button>
          </div>
          <div style={{ display: "flex", gap: 6, alignItems: "center", flexWrap: "wrap", fontSize: 11, color: "var(--text-muted)" }}>
            <span>首次</span>
            <input type="number" min={1} value={r.dv} onChange={(e) => edit(i, { dv: e.target.value })} style={{ ...inp, width: 60, textAlign: "right" }} />
            {unitSel(r.du, (u) => edit(i, { du: u }))}
            <span>后发送</span>
            <label style={{ display: "flex", alignItems: "center", gap: 4, marginLeft: 8, cursor: "pointer", color: r.loop ? "#a78bfa" : "var(--text-muted)" }}>
              <input type="checkbox" checked={r.loop} onChange={(e) => edit(i, { loop: e.target.checked })} style={{ margin: 0 }} />
              ↻ 之后每
            </label>
            {r.loop && (
              <>
                <input type="number" min={1} value={r.lv} onChange={(e) => edit(i, { lv: e.target.value })} style={{ ...inp, width: 60, textAlign: "right", borderColor: "#7c3aed" }} />
                {unitSel(r.lu, (u) => edit(i, { lu: u }))}
                <span>重复</span>
              </>
            )}
          </div>
        </div>
      ))}
      <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
        <button onClick={add} style={{ fontSize: 12, padding: "5px 12px", background: "var(--bg-hover)", color: "var(--text-body)" }}>+ 添加</button>
        <button
          onClick={save} disabled={saving || !dirty}
          style={{ fontSize: 12, padding: "5px 14px", background: dirty ? "var(--accent-blue)" : "var(--text-faintest)", color: "#fff", marginLeft: "auto" }}
        >{saving ? "Saving…" : "Save"}</button>
      </div>
    </div>
  );
}
