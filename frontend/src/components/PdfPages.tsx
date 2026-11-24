import { useEffect, useRef, useState } from "react";
import { fetchRawFileBlob, fetchOfficePdfBlob, getCodeFile } from "../api/sessionApi";

// PDF rendered page-by-page onto canvases with pdf.js. Mobile browsers can't
// show a PDF inside an <iframe> (Android Chrome: blank / download button; iOS:
// first page only), so touch devices use this instead of the native viewer.
// pdf.js is loaded lazily, so it costs nothing until a PDF is opened.

type PDFDoc = import("pdfjs-dist").PDFDocumentProxy;

let pdfjsP: Promise<typeof import("pdfjs-dist")> | null = null;
function loadPdfjs() {
  if (!pdfjsP) {
    pdfjsP = Promise.all([
      import("pdfjs-dist"),
      import("pdfjs-dist/build/pdf.worker.min.mjs?url"),
    ]).then(([lib, worker]) => {
      lib.GlobalWorkerOptions.workerSrc = worker.default;
      return lib;
    });
  }
  return pdfjsP;
}

/** True on phones / tablets, where the iframe PDF viewer doesn't work. */
export function preferCanvasPdf(): boolean {
  if (typeof window === "undefined") return false;
  return window.matchMedia?.("(pointer: coarse)").matches || /Android|iPhone|iPad|iPod/i.test(navigator.userAgent);
}

/** A PDF from a (blob) URL: native viewer on desktop, canvas pages on touch. */
export function PdfFrame({ url, title }: { url: string; title: string }) {
  if (preferCanvasPdf()) return <PdfPages url={url} />;
  return <iframe src={url} title={title} style={{ flex: 1, width: "100%", border: "none", background: "white", minHeight: 0 }} />;
}

export function PdfPages({ url }: { url: string }) {
  const [doc, setDoc] = useState<PDFDoc | null>(null);
  const [error, setError] = useState<string | null>(null);
  const boxRef = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);

  useEffect(() => {
    let alive = true;
    let loaded: PDFDoc | null = null;
    setDoc(null); setError(null);
    loadPdfjs()
      .then((lib) => lib.getDocument({ url, isEvalSupported: false }).promise)
      .then((d) => { loaded = d; if (alive) setDoc(d); else d.destroy(); })
      .catch((e) => { if (alive) setError(String(e?.message ?? e)); });
    return () => { alive = false; loaded?.destroy(); };
  }, [url]);

  useEffect(() => {
    const el = boxRef.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setWidth(el.clientWidth));
    ro.observe(el);
    setWidth(el.clientWidth);
    return () => ro.disconnect();
  }, []);

  return (
    <div ref={boxRef} style={{ flex: 1, minHeight: 0, overflow: "auto", background: "var(--bg-deep)", padding: "8px 0", WebkitOverflowScrolling: "touch" }}>
      {error && <div style={{ padding: 16, color: "var(--accent-red)", fontSize: 13 }}>Failed to render PDF: {error}</div>}
      {!error && !doc && <div style={{ padding: 16, color: "var(--text-muted)", fontSize: 13 }}>Loading PDF…</div>}
      {doc && width > 0 && Array.from({ length: doc.numPages }, (_, i) => (
        <PdfPage key={i} doc={doc} n={i + 1} width={width - 16} total={doc.numPages} />
      ))}
    </div>
  );
}

// One page; rendered only once it scrolls near the viewport so long decks
// don't render every page up front.
function PdfPage({ doc, n, width, total }: { doc: PDFDoc; n: number; width: number; total: number }) {
  const wrapRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [visible, setVisible] = useState(n <= 2);
  const [ratio, setRatio] = useState(0.75); // height / width placeholder until measured

  useEffect(() => {
    if (visible) return;
    const el = wrapRef.current;
    if (!el) return;
    const io = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) setVisible(true); }, { rootMargin: "600px 0px" });
    io.observe(el);
    return () => io.disconnect();
  }, [visible]);

  useEffect(() => {
    if (!visible || width <= 0) return;
    let cancelled = false;
    let task: { cancel: () => void } | null = null;
    doc.getPage(n).then((page) => {
      if (cancelled || !canvasRef.current) return;
      const base = page.getViewport({ scale: 1 });
      setRatio(base.height / base.width);
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const vp = page.getViewport({ scale: (width / base.width) * dpr });
      const c = canvasRef.current;
      c.width = Math.floor(vp.width);
      c.height = Math.floor(vp.height);
      const ctx = c.getContext("2d");
      if (!ctx) return;
      const t = page.render({ canvasContext: ctx, viewport: vp });
      task = t;
      t.promise.catch(() => { /* cancelled */ });
    }).catch(() => { /* destroyed */ });
    return () => { cancelled = true; task?.cancel(); };
  }, [visible, doc, n, width]);

  return (
    <div ref={wrapRef} style={{ margin: "0 8px 10px", position: "relative" }}>
      <canvas ref={canvasRef} style={{ display: "block", width, height: width * ratio, background: "white", boxShadow: "0 1px 4px rgba(0,0,0,0.3)" }} />
      <div style={{ position: "absolute", right: 6, bottom: 4, fontSize: 10, color: "#666", background: "rgba(255,255,255,0.8)", padding: "0 4px", borderRadius: 3 }}>{n} / {total}</div>
    </div>
  );
}

/** A session file shown as PDF: a .pdf as-is, or a presentation converted by
 *  the server (`convert`). While open it watches the file's mtime/size and
 *  reloads (re-converting) when the file changes; the old render stays on
 *  screen until the new one is ready. */
export function SessionPdfViewer({ sessionId, path, convert }: { sessionId: string; path: string; convert?: boolean }) {
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [rev, setRev] = useState(0);
  const [updating, setUpdating] = useState(false);
  const boxRef = useRef<HTMLDivElement>(null);
  const urlRef = useRef<string | null>(null);

  useEffect(() => {
    let alive = true;
    setError(null);
    setUpdating(rev > 0);
    (convert ? fetchOfficePdfBlob : fetchRawFileBlob)(sessionId, path)
      .then((u) => {
        if (!alive) { URL.revokeObjectURL(u); return; }
        if (urlRef.current) URL.revokeObjectURL(urlRef.current);
        urlRef.current = u;
        setUrl(u);
        setUpdating(false);
      })
      .catch((e) => { if (alive) { setError(String(e?.message ?? e)); setUpdating(false); } });
    return () => { alive = false; };
  }, [sessionId, path, convert, rev]);

  useEffect(() => () => { if (urlRef.current) URL.revokeObjectURL(urlRef.current); }, []);

  // Change detection: a cheap meta (stat) request every few seconds while the
  // viewer is actually on screen (not in a hidden tab / background page).
  useEffect(() => {
    let alive = true;
    let sig: string | null = null;
    const check = () => {
      if (document.visibilityState !== "visible" || !boxRef.current || boxRef.current.offsetParent === null) return;
      getCodeFile(sessionId, path, { metaOnly: true })
        .then((d) => {
          if (!alive) return;
          const s = `${d.mtime}:${d.size}`;
          if (sig === null) sig = s;
          else if (s !== sig) { sig = s; setRev((r) => r + 1); }
        })
        .catch(() => { /* gone / transient */ });
    };
    check();
    const t = setInterval(check, 5000);
    document.addEventListener("visibilitychange", check);
    return () => { alive = false; clearInterval(t); document.removeEventListener("visibilitychange", check); };
  }, [sessionId, path]);

  const msg = (text: string, color = "var(--text-muted)") => (
    <div style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center", color, fontSize: 13, padding: 24, textAlign: "center" }}>{text}</div>
  );
  return (
    <div ref={boxRef} style={{ flex: 1, minHeight: 0, display: "flex", flexDirection: "column", position: "relative" }}>
      {error && !url ? msg((convert ? "Preview failed: " : "") + error, "var(--accent-red)")
        : !url ? msg(convert ? "Converting presentation… (first open may take a while)" : "Loading…")
        : <PdfFrame url={url} title={path} />}
      {(updating || (error && url)) && (
        <div style={{
          position: "absolute", top: 8, right: 12, fontSize: 11, padding: "3px 8px", borderRadius: 4, pointerEvents: "none",
          background: "var(--bg-modal)", border: "1px solid var(--border)", color: error ? "var(--accent-red)" : "var(--text-muted)",
        }}>{error ? "Update failed: " + error : "File changed — updating…"}</div>
      )}
    </div>
  );
}
