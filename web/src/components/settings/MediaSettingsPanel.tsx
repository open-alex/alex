import { useCallback, useEffect, useState } from "react";
import { Check, Loader2, Mic, RefreshCw } from "lucide-react";
import { api, type MediaSettingsDTO, type STTTestResultDTO } from "../../api/client";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

export function MediaSettingsPanel({
  onNotify,
}: {
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}) {
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<STTTestResultDTO | null>(null);

  const [sttEnabled, setSttEnabled] = useState(false);
  const [sttBaseURL, setSttBaseURL] = useState("");
  const [sttModel, setSttModel] = useState("whisper-1");
  const [sttLanguage, setSttLanguage] = useState("");
  const [sttTimeoutSec, setSttTimeoutSec] = useState(30);
  const [sttMaxDurSec, setSttMaxDurSec] = useState(600);
  const [sttKeyConfigured, setSttKeyConfigured] = useState(false);
  const [sttAPIKeyInput, setSttAPIKeyInput] = useState("");
  const [clearSTTKey, setClearSTTKey] = useState(false);

  const [maxFileMB, setMaxFileMB] = useState(16);
  const [maxVideoMB, setMaxVideoMB] = useState(50);
  const [maxKeyframes, setMaxKeyframes] = useState(8);
  const [ffmpegAvailable, setFFmpegAvailable] = useState(false);
  const [ffprobeAvailable, setFFprobeAvailable] = useState(false);

  const applyDTO = useCallback((dto: MediaSettingsDTO) => {
    setSttEnabled(dto.stt_enabled);
    setSttBaseURL(dto.stt_base_url || "");
    setSttModel(dto.stt_model || "whisper-1");
    setSttLanguage(dto.stt_language || "");
    setSttTimeoutSec(Math.max(2, Math.round((dto.stt_timeout_ms || 30000) / 1000)));
    setSttMaxDurSec(dto.stt_max_duration_sec || 600);
    setSttKeyConfigured(dto.stt_key_configured);
    setSttAPIKeyInput("");
    setClearSTTKey(false);
    setMaxFileMB(Math.max(1, Math.round((dto.max_file_bytes || 16 << 20) / (1024 * 1024))));
    setMaxVideoMB(Math.max(1, Math.round((dto.max_video_bytes || 50 << 20) / (1024 * 1024))));
    setMaxKeyframes(dto.max_video_keyframes || 8);
    setFFmpegAvailable(dto.ffmpeg_available);
    setFFprobeAvailable(dto.ffprobe_available);
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const dto = await api.getMediaSettings();
      applyDTO(dto);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载语音与多媒体设置失败");
    } finally {
      setLoading(false);
    }
  }, [applyDTO, onNotify]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleSave = async () => {
    setSaving(true);
    setTestResult(null);
    try {
      const dto = await api.updateMediaSettings({
        stt_enabled: sttEnabled,
        stt_base_url: sttBaseURL.trim(),
        stt_model: sttModel.trim(),
        stt_language: sttLanguage.trim(),
        stt_timeout_ms: Math.max(2, Math.min(180, sttTimeoutSec)) * 1000,
        stt_max_duration_sec: Math.max(10, Math.min(3600, sttMaxDurSec)),
        stt_api_key: !clearSTTKey && sttAPIKeyInput.trim() ? sttAPIKeyInput.trim() : undefined,
        clear_stt_api_key: clearSTTKey || undefined,
        max_file_bytes: Math.max(1, Math.min(256, maxFileMB)) * 1024 * 1024,
        max_video_bytes: Math.max(1, Math.min(512, maxVideoMB)) * 1024 * 1024,
        max_video_keyframes: Math.max(1, Math.min(16, maxKeyframes)),
      });
      applyDTO(dto);
      onNotify("success", "语音与多媒体设置已保存");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存失败");
    } finally {
      setSaving(false);
    }
  };

  const handleTest = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      const res = await api.testMediaSettings();
      setTestResult(res);
      onNotify(res.ok ? "success" : "error", res.detail);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "测试语音接口失败");
    } finally {
      setTesting(false);
    }
  };

  if (loading) {
    return (
      <div className="flex items-center gap-2 py-10 text-[13px] text-ink-3">
        <Loader2 className="size-4 animate-spin" />
        <span>正在加载语音与多媒体配置…</span>
      </div>
    );
  }

  return (
    <div key="tab-media" className="ade-tab-enter space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">语音与多媒体</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            接入任意 OpenAI 兼容的语音转文字接口（<code className="font-mono text-[11.5px]">POST /audio/transcriptions</code>），
            统一服务 Web 麦克风录音、飞书语音消息与视频音轨。API Key 加密保存于 Hub Vault（<code className="font-mono text-[11.5px]">system / STT_API_KEY</code>）。
          </p>
        </div>
        <div className="flex items-center gap-1.5">
          <ValuePill tone={ffmpegAvailable ? "green" : "neutral"}>
            ffmpeg {ffmpegAvailable ? "已就绪" : "未安装"}
          </ValuePill>
          <ValuePill tone={ffprobeAvailable ? "green" : "neutral"}>
            ffprobe {ffprobeAvailable ? "已就绪" : "未安装"}
          </ValuePill>
        </div>
      </div>

      <section className="ade-card space-y-4 p-4">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <Mic className="size-4 text-ink-2" />
            <div>
              <div className="text-[13.5px] font-medium text-ink">启用语音自动转写（STT）</div>
              <div className="text-[12px] text-ink-3">
                未启用或转写失败时仍会保留原音频，并支持在气泡内一键重试。
              </div>
            </div>
          </div>
          <label className="inline-flex cursor-pointer items-center gap-2 text-[12.5px] font-medium text-ink">
            <input
              type="checkbox"
              checked={sttEnabled}
              onChange={(e) => setSttEnabled(e.target.checked)}
              className="size-4 accent-ink"
            />
            <span>{sttEnabled ? "已开启" : "已关闭"}</span>
          </label>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label className="space-y-1 sm:col-span-2">
            <span className="text-[12px] font-medium text-ink-2">Base URL</span>
            <input
              type="url"
              value={sttBaseURL}
              onChange={(e) => setSttBaseURL(e.target.value)}
              placeholder="https://api.openai.com/v1"
              className="ade-input w-full font-mono text-[12.5px]"
            />
          </label>

          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">Model</span>
            <input
              type="text"
              value={sttModel}
              onChange={(e) => setSttModel(e.target.value)}
              placeholder="whisper-1"
              className="ade-input w-full font-mono text-[12.5px]"
            />
          </label>

          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">语言提示（可选，留空自动识别）</span>
            <input
              type="text"
              value={sttLanguage}
              onChange={(e) => setSttLanguage(e.target.value)}
              placeholder="zh"
              className="ade-input w-full font-mono text-[12.5px]"
            />
          </label>

          <div className="space-y-1 sm:col-span-2">
            <div className="flex items-center justify-between text-[12px]">
              <span className="font-medium text-ink-2">
                API Key{" "}
                <span className="font-normal text-ink-3">
                  {clearSTTKey
                    ? "（保存后将清除）"
                    : sttKeyConfigured
                      ? "（已安全存入 Vault，留空则保持不变）"
                      : "（未配置；自建无鉴权网关可留空）"}
                </span>
              </span>
              {sttKeyConfigured && !clearSTTKey && (
                <button
                  type="button"
                  onClick={() => {
                    setClearSTTKey(true);
                    setSttAPIKeyInput("");
                  }}
                  className="text-[11.5px] text-red hover:underline"
                >
                  清除已存密钥
                </button>
              )}
              {clearSTTKey && (
                <button
                  type="button"
                  onClick={() => setClearSTTKey(false)}
                  className="text-[11.5px] text-accent hover:underline"
                >
                  撤销清除
                </button>
              )}
            </div>
            <input
              type="password"
              value={sttAPIKeyInput}
              disabled={clearSTTKey}
              onChange={(e) => setSttAPIKeyInput(e.target.value)}
              placeholder={sttKeyConfigured ? "••••••••（输入新密钥以替换）" : "sk-..."}
              autoComplete="new-password"
              className="ade-input w-full font-mono text-[12.5px] disabled:opacity-50"
            />
          </div>

          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">单次转写超时（秒）</span>
            <input
              type="number"
              min={2}
              max={180}
              value={sttTimeoutSec}
              onChange={(e) => setSttTimeoutSec(Number(e.target.value) || 30)}
              className="ade-input w-full text-[12.5px]"
            />
          </label>

          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">最大转写时长（秒）</span>
            <input
              type="number"
              min={10}
              max={3600}
              value={sttMaxDurSec}
              onChange={(e) => setSttMaxDurSec(Number(e.target.value) || 600)}
              className="ade-input w-full text-[12.5px]"
            />
          </label>
        </div>

        {testResult && (
          <div
            className={`rounded-[9px] border px-3 py-2 text-[12px] ${
              testResult.ok
                ? "border-green/30 bg-green-tint/50 text-green"
                : "border-red/30 bg-red-tint/50 text-red"
            }`}
          >
            {testResult.detail}
            {testResult.latency_ms > 0 ? ` · ${testResult.latency_ms} ms` : ""}
          </div>
        )}
      </section>

      <section className="ade-card space-y-3 p-4">
        <div className="text-[13.5px] font-medium text-ink">附件体积与视频抽帧上限</div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">图片 / 音频 / 文件上限（MB）</span>
            <input
              type="number"
              min={1}
              max={256}
              value={maxFileMB}
              onChange={(e) => setMaxFileMB(Number(e.target.value) || 16)}
              className="ade-input w-full text-[12.5px]"
            />
          </label>
          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">视频上传上限（MB）</span>
            <input
              type="number"
              min={1}
              max={512}
              value={maxVideoMB}
              onChange={(e) => setMaxVideoMB(Number(e.target.value) || 50)}
              className="ade-input w-full text-[12.5px]"
            />
          </label>
          <label className="space-y-1">
            <span className="text-[12px] font-medium text-ink-2">视频最大抽帧数</span>
            <input
              type="number"
              min={1}
              max={16}
              value={maxKeyframes}
              onChange={(e) => setMaxKeyframes(Number(e.target.value) || 8)}
              className="ade-input w-full text-[12.5px]"
            />
          </label>
        </div>
        {!ffmpegAvailable && (
          <p className="text-[11.5px] text-ink-3">
            提示：当前 Hub 主机未检测到 <code className="font-mono">ffmpeg</code>，飞书 <code className="font-mono">opus</code> 自动转 WAV 与视频关键帧抽取将自动降级跳过。
          </p>
        )}
      </section>

      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button variant="secondary" size="sm" disabled={testing || saving} onClick={() => void handleTest()}>
          {testing ? <Loader2 className="size-3.5 animate-spin" /> : <RefreshCw className="size-3.5" />}
          <span>测试语音接口</span>
        </Button>
        <Button variant="primary" size="sm" disabled={saving} onClick={() => void handleSave()}>
          {saving ? <Loader2 className="size-3.5 animate-spin" /> : <Check className="size-3.5" />}
          <span>保存设置</span>
        </Button>
      </div>
    </div>
  );
}
