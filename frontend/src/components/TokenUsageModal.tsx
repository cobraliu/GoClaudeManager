import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { formatTokens, getSessionTokenUsage, type SessionTokenUsage, type TokenTotals, type TokenModelTotals } from "../api/sessionApi";
import { ago, fmtTime } from "./FileInfoButton";

// Session token usage: all-time, last 7 days, and per day, optionally narrowed
// to one model. The server computes in the background (incrementally) — while
// it reports "computing"/"refreshing" we poll and show what is stored.

const POLL_MS = 1500;
const POLL_MAX = 120; // ~3 min

const EMPTY: TokenTotals = { input: 0, output: 0, cache_creation: 0, cache_read: 0, total: 0, messages: 0 };

function pick(all: TokenTotals, models: TokenModelTotals[] | undefined, model: string): TokenTotals {
  if (!model) return all;
  return models?.find((m) => m.model === model) ?? EMPTY;
}

const full = (n: number) => n.toLocaleString();
const secs = (iso: string | null) => (iso ? Math.floor(new Date(iso).getTime() / 1000) : null);
const shortModel = (m: string) => m.replace(/^claude-/, "").replace(/-\d{8}$/, "");

export function TokenUsageModal({ sessionId, onClose }: { sessionId: string; onClose: () => void }) {
  const [data, setData] = useState<SessionTokenUsage | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [model, setModel] = useState("");

  useEffect(() => {
    let alive = true;
    let timer: number | undefined;
    let polls = 0;
    const load = () => {
      getSessionTokenUsage(sessionId)
        .then((d) => {
          if (!alive) return;
          setData(d);
          setError(null);
          if (d.status !== "ready" && ++polls < POLL_MAX) timer = window.setTimeout(load, POLL_MS);
        })
        .catch((e) => { if (alive) setError(e instanceof Error ? e.message : String(e)); });
    };
    load();
    return () => { alive = false; window.clearTimeout(timer); };
  }, [sessionId]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const computing = data?.status === "computing";
  const total = data ? pick(data.total, data.models, model) : EMPTY;
  const week = data ? pick(data.week, data.week_models, model) : EMPTY;
  const days = data?.days.map((d) => ({ date: d.date, t: pick(d, d.models, model) })) ?? [];
  const dayMax = Math.max(1, ...days.map((d) => d.t.total));
  const computedAt = secs(data?.computed_at ?? null);

  return createPortal(
    <div
      onClick={onClose}
      style={{ position: "fixed", inset: 0, zIndex: 5000, background: "rgba(0,0,0,0.5)", display: "flex", alignItems: "center", justifyContent: "center", padding: 12 }}
    >
      <div
        onClick={(e) => e.stopPropagation()}
        style={{
          width: "min(720px, 100%)", maxHeight: "90vh", overflowY: "auto",
          background: "var(--bg-modal)", border: "1px solid var(--border)", borderRadius: 8,
          boxShadow: "0 12px 40px rgba(0,0,0,0.45)", padding: "14px 16px", fontSize: 12, color: "var(--text-primary)",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 8, marginBottom: 6 }}>
          <div style={{ fontSize: 14, fontWeight: 600 }}>Token usage</div>
          {data && data.status !== "ready" && (
            <span style={{ fontSize: 11, color: "var(--accent-yellow, #d7a400)" }}>
              {computing ? "computing…" : "updating…"}
            </span>
          )}
          <div style={{ flex: 1 }} />
          <button onClick={onClose} title="Close" style={{ background: "none", border: "none", color: "var(--text-muted)", fontSize: 16, cursor: "pointer", padding: "0 4px" }}>✕</button>
        </div>

        {/* Provenance: when the numbers were computed and what they cover. */}
        <div style={{ color: "var(--text-faint)", fontSize: 11, lineHeight: 1.6, marginBottom: 10 }}>
          <div>
            Computed: {computedAt ? <>{fmtTime(computedAt)} · {ago(computedAt)}</> : "—"}
          </div>
          {data && data.files > 0 && (
            <div>
              Covers {data.files - data.subagents} transcript{data.subagents > 0 && ` + ${data.subagents} subagent transcript${data.subagents === 1 ? "" : "s"}`}
              {data.first_at && data.last_at && <> · {fmtTime(secs(data.first_at)!)} → {fmtTime(secs(data.last_at)!)}</>}
            </div>
          )}
          {data && data.files === 0 && <div>No transcript yet.</div>}
        </div>

        {error && <div style={{ color: "var(--accent-red)", marginBottom: 8 }}>{error}</div>}
        {data?.error && <div style={{ color: "var(--accent-red)", marginBottom: 8 }}>Last update failed: {data.error}</div>}

        {!data && !error && <div style={{ color: "var(--text-muted)", padding: "20px 0" }}>Loading…</div>}
        {computing && (
          <div style={{ color: "var(--text-muted)", padding: "16px 0" }}>
            Computing in the background (first run parses the whole transcript; later updates only read new lines)…
          </div>
        )}

        {data && !computing && (
          <>
            {data.models.length > 1 && (
              <div style={{ display: "flex", flexWrap: "wrap", gap: 4, marginBottom: 10 }}>
                {["", ...data.models.map((m) => m.model)].map((m) => (
                  <button
                    key={m || "all"}
                    onClick={() => setModel(m)}
                    title={m || "All models"}
                    style={{
                      fontSize: 11, padding: "2px 9px", borderRadius: 10, cursor: "pointer",
                      border: "1px solid " + (model === m ? "var(--accent-blue, #4a90e2)" : "var(--border)"),
                      background: model === m ? "var(--bg-hover)" : "transparent",
                      color: model === m ? "var(--text-primary)" : "var(--text-muted)",
                    }}
                  >
                    {m ? shortModel(m) : "All models"}
                  </button>
                ))}
              </div>
            )}

            <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(220px, 1fr))", gap: 10, marginBottom: 12 }}>
              <SummaryCard title="All time" t={total} />
              <SummaryCard title="Last 7 days" t={week} />
            </div>

            <div style={{ fontWeight: 600, marginBottom: 4 }}>Last 7 days, per day</div>
            <div style={{ overflowX: "auto" }}>
              <table style={{ width: "100%", borderCollapse: "collapse", fontVariantNumeric: "tabular-nums" }}>
                <thead>
                  <tr style={{ color: "var(--text-faint)", textAlign: "right" }}>
                    <th style={{ ...th, textAlign: "left" }}>Day</th>
                    <th style={th}>Total</th>
                    <th style={{ ...th, width: "28%" }} />
                    <th style={th}>Input</th>
                    <th style={th}>Output</th>
                    <th style={th}>Cache write</th>
                    <th style={th}>Cache read</th>
                    <th style={th}>Msgs</th>
                  </tr>
                </thead>
                <tbody>
                  {[...days].reverse().map(({ date, t }) => (
                    <tr key={date} style={{ borderTop: "1px solid var(--bg-hover)", textAlign: "right", color: t.total ? undefined : "var(--text-faint)" }}>
                      <td style={{ ...td, textAlign: "left", whiteSpace: "nowrap" }}>
                        {date.slice(5)} <span style={{ color: "var(--text-faint)" }}>{weekday(date)}</span>
                      </td>
                      <td style={{ ...td, fontWeight: 600 }} title={full(t.total)}>{formatTokens(t.total)}</td>
                      <td style={td}>
                        <div style={{ height: 6, borderRadius: 3, background: "var(--accent-blue, #4a90e2)", opacity: 0.7, width: `${(t.total / dayMax) * 100}%` }} />
                      </td>
                      <td style={td} title={full(t.input)}>{formatTokens(t.input)}</td>
                      <td style={td} title={full(t.output)}>{formatTokens(t.output)}</td>
                      <td style={td} title={full(t.cache_creation)}>{formatTokens(t.cache_creation)}</td>
                      <td style={td} title={full(t.cache_read)}>{formatTokens(t.cache_read)}</td>
                      <td style={td}>{t.messages}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            {data.models.length > 0 && !model && (
              <>
                <div style={{ fontWeight: 600, margin: "12px 0 4px" }}>By model (all time)</div>
                <table style={{ width: "100%", borderCollapse: "collapse", fontVariantNumeric: "tabular-nums" }}>
                  <tbody>
                    {data.models.map((m) => (
                      <tr key={m.model} style={{ borderTop: "1px solid var(--bg-hover)", textAlign: "right" }}>
                        <td style={{ ...td, textAlign: "left", fontFamily: "monospace" }}>{m.model}</td>
                        <td style={{ ...td, fontWeight: 600 }} title={full(m.total)}>{formatTokens(m.total)}</td>
                        <td style={{ ...td, color: "var(--text-faint)" }}>
                          in {formatTokens(m.input)} · out {formatTokens(m.output)} · cache w {formatTokens(m.cache_creation)} · r {formatTokens(m.cache_read)}
                        </td>
                        <td style={td}>{m.messages} msgs</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </>
            )}
            <div style={{ color: "var(--text-faint)", fontSize: 11, marginTop: 10 }}>
              Total = input + output + cache write + cache read. Days follow this browser's time zone.
            </div>
          </>
        )}
      </div>
    </div>,
    document.body,
  );
}

const th: React.CSSProperties = { fontWeight: 500, padding: "3px 6px", whiteSpace: "nowrap" };
const td: React.CSSProperties = { padding: "4px 6px" };

function weekday(date: string): string {
  const [y, m, d] = date.split("-").map(Number);
  return new Date(y, m - 1, d).toLocaleDateString(undefined, { weekday: "short" });
}

function SummaryCard({ title, t }: { title: string; t: TokenTotals }) {
  const row = (label: string, n: number) => (
    <>
      <span style={{ color: "var(--text-faint)" }}>{label}</span>
      <span style={{ textAlign: "right" }} title={full(n)}>{formatTokens(n)}</span>
    </>
  );
  return (
    <div style={{ border: "1px solid var(--border)", borderRadius: 6, padding: "8px 10px", fontVariantNumeric: "tabular-nums" }}>
      <div style={{ color: "var(--text-muted)", marginBottom: 2 }}>{title}</div>
      <div style={{ fontSize: 20, fontWeight: 600, marginBottom: 6 }} title={full(t.total)}>{formatTokens(t.total)}</div>
      <div style={{ display: "grid", gridTemplateColumns: "1fr auto", rowGap: 2 }}>
        {row("Input", t.input)}
        {row("Output", t.output)}
        {row("Cache write", t.cache_creation)}
        {row("Cache read", t.cache_read)}
        <span style={{ color: "var(--text-faint)" }}>Messages</span><span style={{ textAlign: "right" }}>{t.messages.toLocaleString()}</span>
      </div>
    </div>
  );
}
