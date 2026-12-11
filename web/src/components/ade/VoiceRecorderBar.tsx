import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Mic, X } from "lucide-react";

const BAR_COUNT = 18;
const IDLE_BARS = Array.from({ length: BAR_COUNT }, () => 0.18);

function pickRecorderMimeType(): { mimeType: string; ext: string } {
  if (typeof MediaRecorder === "undefined" || typeof MediaRecorder.isTypeSupported !== "function") {
    return { mimeType: "audio/webm", ext: "webm" };
  }
  const candidates = [
    { mimeType: "audio/webm;codecs=opus", ext: "webm" },
    { mimeType: "audio/webm", ext: "webm" },
    { mimeType: "audio/ogg;codecs=opus", ext: "ogg" },
    { mimeType: "audio/mp4", ext: "m4a" },
  ];
  for (const c of candidates) {
    if (MediaRecorder.isTypeSupported(c.mimeType)) return c;
  }
  return { mimeType: "", ext: "webm" };
}

export function isVoiceRecordingSupported(): { supported: boolean; reason?: string } {
  if (typeof window === "undefined") return { supported: false, reason: "当前环境不支持录音" };
  if (!window.isSecureContext) {
    return { supported: false, reason: "语音录制需要 HTTPS 或 localhost 安全上下文" };
  }
  if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === "undefined") {
    return { supported: false, reason: "当前浏览器不支持麦克风录制" };
  }
  return { supported: true };
}

export function VoiceRecorderTrigger({
  disabled,
  size = "md",
  onStart,
}: {
  disabled?: boolean;
  size?: "sm" | "md";
  onStart: () => void;
}) {
  const support = isVoiceRecordingSupported();
  const dim = size === "sm" ? "size-7" : "size-8";
  const iconCls = size === "sm" ? "size-3.5" : "size-4";
  return (
    <button
      type="button"
      disabled={disabled || !support.supported}
      onClick={onStart}
      title={support.supported ? "语音输入（录制并转文字）" : support.reason}
      aria-label="语音输入"
      className={`inline-flex ${dim} shrink-0 items-center justify-center rounded-full text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:cursor-not-allowed disabled:opacity-35`}
    >
      <Mic className={iconCls} />
    </button>
  );
}

export function VoiceRecorderBar({
  onCancel,
  onComplete,
  onError,
}: {
  onCancel: () => void;
  onComplete: (file: File, durationMs: number) => void;
  onError: (message: string) => void;
}) {
  const [elapsedMs, setElapsedMs] = useState(0);
  const [bars, setBars] = useState<number[]>(IDLE_BARS);

  const recorderRef = useRef<MediaRecorder | null>(null);
  const streamRef = useRef<MediaStream | null>(null);
  const audioCtxRef = useRef<AudioContext | null>(null);
  const rafRef = useRef<number | null>(null);
  const timerRef = useRef<number | null>(null);
  const chunksRef = useRef<Blob[]>([]);
  const startedAtRef = useRef<number>(Date.now());
  const canceledRef = useRef(false);
  const metaRef = useRef<{ mimeType: string; ext: string }>({ mimeType: "audio/webm", ext: "webm" });
  const callbacksRef = useRef({ onCancel, onComplete, onError });
  callbacksRef.current = { onCancel, onComplete, onError };

  const teardown = useCallback(() => {
    if (rafRef.current !== null) {
      cancelAnimationFrame(rafRef.current);
      rafRef.current = null;
    }
    if (timerRef.current !== null) {
      window.clearInterval(timerRef.current);
      timerRef.current = null;
    }
    if (streamRef.current) {
      for (const track of streamRef.current.getTracks()) track.stop();
      streamRef.current = null;
    }
    if (audioCtxRef.current) {
      void audioCtxRef.current.close().catch(() => {});
      audioCtxRef.current = null;
    }
  }, []);

  useEffect(() => {
    let active = true;
    canceledRef.current = false;
    chunksRef.current = [];
    const chosen = pickRecorderMimeType();
    metaRef.current = chosen;

    navigator.mediaDevices
      .getUserMedia({ audio: true })
      .then((stream) => {
        if (!active) {
          for (const t of stream.getTracks()) t.stop();
          return;
        }
        streamRef.current = stream;
        const rec = chosen.mimeType
          ? new MediaRecorder(stream, { mimeType: chosen.mimeType })
          : new MediaRecorder(stream);
        recorderRef.current = rec;
        startedAtRef.current = Date.now();
        rec.ondataavailable = (ev) => {
          if (ev.data && ev.data.size > 0) {
            chunksRef.current.push(ev.data);
          }
        };
        rec.onerror = () => {
          teardown();
          callbacksRef.current.onError("录音中断，请检查麦克风权限");
          callbacksRef.current.onCancel();
        };
        rec.onstop = () => {
          const durationMs = Math.max(500, Date.now() - startedAtRef.current);
          const blobs = chunksRef.current;
          teardown();
          if (canceledRef.current || blobs.length === 0) {
            return;
          }
          const finalType = rec.mimeType || metaRef.current.mimeType || "audio/webm";
          const ext = finalType.includes("mp4")
            ? "m4a"
            : finalType.includes("ogg")
              ? "ogg"
              : metaRef.current.ext;
          const stamp = new Date().toISOString().slice(11, 19).replace(/:/g, "");
          const file = new File(blobs, `voice-${stamp}.${ext}`, { type: finalType });
          callbacksRef.current.onComplete(file, durationMs);
        };
        rec.start(250);

        timerRef.current = window.setInterval(() => {
          setElapsedMs(Date.now() - startedAtRef.current);
        }, 200);

        const AudioCtor =
          window.AudioContext ||
          (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
        if (AudioCtor) {
          try {
            const actx = new AudioCtor();
            audioCtxRef.current = actx;
            const src = actx.createMediaStreamSource(stream);
            const analyser = actx.createAnalyser();
            analyser.fftSize = 64;
            src.connect(analyser);
            const data = new Uint8Array(analyser.frequencyBinCount);
            const tick = () => {
              analyser.getByteFrequencyData(data);
              const next: number[] = [];
              const step = Math.max(1, Math.floor(data.length / BAR_COUNT));
              for (let i = 0; i < BAR_COUNT; i++) {
                const v = (data[i * step] ?? 0) / 255;
                next.push(Math.max(0.16, Math.min(1, v * 1.35)));
              }
              setBars(next);
              rafRef.current = requestAnimationFrame(tick);
            };
            rafRef.current = requestAnimationFrame(tick);
          } catch {
            // Fallback gracefully to static idle meter bars.
          }
        }
      })
      .catch((err: unknown) => {
        if (!active) return;
        teardown();
        const msg =
          err instanceof DOMException && err.name === "NotAllowedError"
            ? "未获得麦克风权限，请在浏览器地址栏允许麦克风访问"
            : "无法启动麦克风录制";
        callbacksRef.current.onError(msg);
        callbacksRef.current.onCancel();
      });

    return () => {
      active = false;
      canceledRef.current = true;
      const rec = recorderRef.current;
      if (rec && rec.state !== "inactive") {
        try {
          rec.stop();
        } catch {
          // ignore
        }
      }
      teardown();
    };
  }, [teardown]);

  const handleCancel = () => {
    canceledRef.current = true;
    const rec = recorderRef.current;
    if (rec && rec.state !== "inactive") {
      try {
        rec.stop();
      } catch {
        teardown();
      }
    } else {
      teardown();
    }
    onCancel();
  };

  const handleFinish = () => {
    canceledRef.current = false;
    const rec = recorderRef.current;
    if (rec && rec.state !== "inactive") {
      rec.stop();
    } else {
      onCancel();
    }
  };

  const secTotal = Math.floor(elapsedMs / 1000);
  const mm = String(Math.floor(secTotal / 60)).padStart(2, "0");
  const ss = String(secTotal % 60).padStart(2, "0");

  return (
    <div
      className="flex min-h-[34px] items-center gap-2.5 rounded-[10px] bg-inset/80 px-2.5 py-1"
      role="status"
      aria-live="polite"
    >
      <button
        type="button"
        onClick={handleCancel}
        aria-label="取消录音"
        title="取消录音"
        className="inline-flex size-7 shrink-0 items-center justify-center rounded-full text-ink-3 transition-colors hover:bg-hover hover:text-ink"
      >
        <X className="size-4" />
      </button>
      <span className="size-2 shrink-0 animate-pulse rounded-full bg-red" />
      <div className="flex h-5 flex-1 items-center gap-[3px] overflow-hidden" aria-hidden="true">
        {bars.map((level, i) => (
          <span
            key={i}
            className="w-[3px] shrink-0 rounded-full bg-ink-2 transition-[height] duration-75"
            style={{ height: `${Math.round(level * 18)}px` }}
          />
        ))}
      </div>
      <span className="shrink-0 font-mono text-[12px] tabular-nums text-ink-2">
        {mm}:{ss}
      </span>
      <button
        type="button"
        onClick={handleFinish}
        className="inline-flex h-7 shrink-0 items-center gap-1 rounded-full bg-ink px-3 text-[12px] font-medium text-canvas transition-opacity hover:opacity-88"
      >
        <Check className="size-3.5" />
        <span>完成并转写</span>
      </button>
    </div>
  );
}
