// Tiny global toast: non-blocking notices at the bottom of the screen, instead
// of window.alert() (which freezes the page until dismissed). Plain DOM so it
// can be called from anywhere — event handlers, async callbacks, non-React
// code — without a provider. Toasts stack; each fades after its timeout
// (errors stay longer) and can be clicked away.

export type ToastKind = "success" | "error" | "info";

const COLORS: Record<ToastKind, string> = {
  success: "rgba(46,160,67,0.95)",
  error: "rgba(200,50,50,0.96)",
  info: "rgba(40,90,170,0.95)",
};

let host: HTMLDivElement | null = null;

function getHost(): HTMLDivElement {
  if (host && document.body.contains(host)) return host;
  host = document.createElement("div");
  Object.assign(host.style, {
    position: "fixed", bottom: "18px", left: "50%", transform: "translateX(-50%)",
    zIndex: "10050", display: "flex", flexDirection: "column", alignItems: "center", gap: "6px",
    pointerEvents: "none", maxWidth: "80vw",
  } as Partial<CSSStyleDeclaration>);
  document.body.appendChild(host);
  return host;
}

export function showToast(message: string, kind: ToastKind = "info", ms?: number) {
  const el = document.createElement("div");
  el.textContent = message;
  el.title = message;
  Object.assign(el.style, {
    background: COLORS[kind], color: "#fff", fontSize: "12px", padding: "6px 12px", borderRadius: "4px",
    boxShadow: "0 2px 8px rgba(0,0,0,0.4)", maxWidth: "80vw", overflow: "hidden", textOverflow: "ellipsis",
    whiteSpace: "nowrap", pointerEvents: "auto", cursor: "pointer", transition: "opacity .25s",
  } as Partial<CSSStyleDeclaration>);
  const remove = () => {
    el.style.opacity = "0";
    window.setTimeout(() => el.remove(), 260);
  };
  el.onclick = remove;
  getHost().appendChild(el);
  window.setTimeout(remove, ms ?? (kind === "error" ? 6000 : 2200));
}

/** Error text for an unknown thrown value. */
export function errText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
