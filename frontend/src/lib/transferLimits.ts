import { useEffect, useState } from "react";
import { getConfig } from "../api/sessionApi";

// Admin-configurable transfer caps (config download_max_size / upload_max_size).
// The server enforces them; the UI only pre-checks so users get a clear message
// instead of a 413. Defaults mirror internal/config until /api/config answers.
export interface TransferLimits {
  downloadMax: number; // bytes
  uploadMax: number;   // bytes
}

const DEFAULTS: TransferLimits = { downloadMax: 128 * 1024 * 1024, uploadMax: 8 * 1024 * 1024 };

let cached: TransferLimits | null = null;
let inflight: Promise<TransferLimits> | null = null;

export function loadTransferLimits(): Promise<TransferLimits> {
  if (cached) return Promise.resolve(cached);
  if (!inflight) {
    inflight = getConfig()
      .then((c) => {
        cached = {
          downloadMax: c.download_max_size || DEFAULTS.downloadMax,
          uploadMax: c.upload_max_size || DEFAULTS.uploadMax,
        };
        return cached;
      })
      .catch(() => {
        inflight = null; // retry on next mount
        return DEFAULTS;
      });
  }
  return inflight;
}

export function useTransferLimits(): TransferLimits {
  const [limits, setLimits] = useState<TransferLimits>(cached ?? DEFAULTS);
  useEffect(() => {
    let alive = true;
    loadTransferLimits().then((l) => { if (alive) setLimits(l); });
    return () => { alive = false; };
  }, []);
  return limits;
}

export const toMB = (bytes: number) => Math.round((bytes / 1024 / 1024) * 100) / 100;
