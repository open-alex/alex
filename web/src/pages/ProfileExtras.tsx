import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ImagePlus } from "lucide-react";
import { Link } from "wouter";
import { api, type PersonalSettings } from "@/api/client";
import { meetApi, useAlex, useMeeting, useMeetingHistory } from "@/api/meet";
import { AlexFace, DRAWN } from "@/components/AlexFace";
import { Button } from "@/components/affect/button-clean";
import { useBeginMeeting } from "@/components/Meet";
import { PortraitHistory } from "@/components/MeetPortrait";

const hint = "text-[12px] text-[var(--ink-3)] leading-relaxed";
const block = "border-t border-[var(--hairline)] py-[18px]";
const heading = "text-[15px] font-semibold";
const alert = "m-0 text-[12.5px] text-[var(--danger-fg)]";

/** 浏览器裁成方的再传，照片的方向和 HEIC 都由它处理。 */
async function squarePicture(file: File): Promise<Blob> {
  const img = await createImageBitmap(file).catch(() => {
    throw new Error(t`这张图片用不了，请换一张 PNG 或 JPEG`);
  });
  const side = Math.min(img.width, img.height);
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 256;
  const paint = canvas.getContext("2d")!;
  paint.fillStyle = "#fff";
  paint.fillRect(0, 0, 256, 256);
  paint.drawImage(img, (img.width - side) / 2, (img.height - side) / 2, side, side, 0, 0, 256, 256);
  return new Promise((done, fail) => canvas.toBlob((b) => (b ? done(b) : fail(new Error(t`这张图片用不了，请换一张 PNG 或 JPEG`))), "image/jpeg", 0.92));
}

/** 本人给 Alex 起的名字，和它的样子。 */
export function AlexLook({ name, change }: { name: string; change: (name: string) => void }) {
  const qc = useQueryClient();
  const { face } = useAlex();
  const shown = name.trim() || "Alex";
  const set = useMutation({
    mutationFn: async (to: string | File) => meetApi.setFace(typeof to === "string" ? to : await squarePicture(to)),
    onSuccess: (look) => qc.setQueryData(["look"], look),
  });
  return (
    <section className={block} aria-label={t`Alex 的名字和头像`}>
      <strong className={heading}>{t`Alex 的名字和头像`}</strong>
      <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-3">
        <AlexFace name={shown} face={face} size={46} round />
        <input
          aria-label={t`你怎么叫它`}
          type="text"
          autoComplete="off"
          maxLength={24}
          placeholder="Alex"
          value={name}
          onChange={(e) => change(e.target.value)}
          className="ws-input !w-40"
        />
        <div role="radiogroup" aria-label={t`挑一个头像`} className="flex flex-wrap items-center gap-1.5">
          {["", ...Object.keys(DRAWN)].map((id, i) => (
            <button
              key={id}
              type="button"
              role="radio"
              aria-checked={face === id}
              aria-label={id ? t`图案 ${i}` : t`用名字的头一个字`}
              disabled={set.isPending}
              onClick={() => set.mutate(id)}
              className={`flex rounded-full p-0.5 transition-shadow ${face === id ? "shadow-[0_0_0_2px_var(--ink)]" : "hover:shadow-[0_0_0_1px_var(--border-strong)]"}`}
            >
              <AlexFace name={shown} face={id} size={28} round />
            </button>
          ))}
          <label className="inline-flex h-8 cursor-pointer items-center gap-1 rounded-full border border-dashed border-[var(--border-strong)] px-3 text-[12.5px] text-[var(--ink-2)] hover:bg-[var(--fill)] focus-within:outline-2 focus-within:outline-[var(--working-fg)]">
            <ImagePlus className="size-3.5" strokeWidth={1.75} />
            {set.isPending ? t`正在换…` : t`传一张`}
            <input
              type="file"
              accept="image/*"
              aria-label={t`传一张图片当头像`}
              className="sr-only"
              onChange={(e) => {
                const file = e.target.files?.[0];
                if (file) set.mutate(file);
                e.target.value = "";
              }}
            />
          </label>
        </div>
      </div>
      {set.error && <p role="alert" className={alert + " mt-2"}>{set.error.message}</p>}
      <p className={hint + " m-0 mt-2.5"}><Trans>
        名字和头像用在网页里，名字也用在你和它的飞书私聊里。飞书里机器人的头像是应用图标，要到<a className="underline underline-offset-2" href="https://open.feishu.cn/app" target="_blank" rel="noreferrer">飞书开放平台</a>的应用里换「应用图标」，再发布一个版本才会生效。
      </Trans></p>
    </section>
  );
}

/** 「互相认识」，档案里有东西以后叫「重新认识一下」。 */
export function MeetAgain({ saved, dirty }: { saved: PersonalSettings; dirty: boolean }) {
  const meeting = useMeeting().data;
  const begin = useBeginMeeting();
  const known = [saved.name, saved.assistant, saved.preferences, saved.style, saved.focus, saved.tools, saved.projects].some((s) => s?.trim());
  const going = meeting && !["", "offered", "skipped", "done"].includes(meeting.state);
  return (
    <section className={block} aria-label={known ? t`重新认识一下` : t`互相认识`}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="min-w-0 flex-1 basis-60">
          <strong className={heading}>{known ? t`重新认识一下` : t`互相认识`}</strong>
          <p className={hint + " m-0 mt-1"}>
            {known ? t`聊几句，你同意的话再看看最近的对话。把变化写进一篇完整画像，点了保存才会改档案。` : t`聊几句，你同意的话再看看以前的对话，写成草稿给你过目。点了保存才会写进来。`}
          </p>
        </div>
        <Button size="sm" variant="secondary" disabled={dirty} loading={begin.isPending} onClick={() => begin.mutate({ action: "begin" })}>{going ? t`接着聊` : t`开始`}</Button>
      </div>
      {begin.error && <p role="alert" className={alert + " mt-2"}>{begin.error.message}</p>}
    </section>
  );
}

export function ProfileExtras({ saved, dirty }: { saved: PersonalSettings; dirty: boolean }) {
  const history = useMeetingHistory();
  return (
    <>
      <PortraitHistory items={history.data ?? []} />
      {history.error && <p role="alert" className={alert}>{history.error.message}</p>}
      <section className={block}>
        <p className={hint + " m-0"}>{t`也可以在对话里直接说，比如「以后叫我小林」「以后回答先给结论」。Alex 照你的原话改这里，并当场告诉你改了什么。`}</p>
        <Link className={hint + " underline underline-offset-4"} href="/knowledge">{t`管理知识库中的偏好候选`}</Link>
      </section>
      <Versions saved={saved} dirty={dirty} />
    </>
  );
}

const columns = ["name", "assistant", "preferences", "style", "focus", "tools", "projects"] as const;
const linesOf = (p: PersonalSettings) => columns.flatMap((c) => (p[c] ?? "").split("\n")).map((l) => l.trim()).filter(Boolean);

/** 退回哪一版，先看清会回来什么、会没了什么。 */
function Versions({ saved, dirty }: { saved: PersonalSettings; dirty: boolean }) {
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["profileVersions", saved.revision], queryFn: meetApi.versions, retry: false, gcTime: 0 });
  const back = useMutation({
    mutationFn: (id: string) => meetApi.goBack(id, saved.revision),
    onSettled: () => {
      for (const key of ["personalSettings", "look", "profileVersions"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  const now = linesOf(saved);
  if (!list.data?.length) return null;
  return (
    <section className={block} aria-label={t`以前的版本`}>
      <details>
        <summary className={heading + " cursor-pointer"}>{t`以前的版本`}</summary>
        <p className={hint + " m-0 mt-1"}>{t`每次改动前的样子，留最近 5 版。退回以后，现在这一版也留着。`}</p>
        {list.data.map((v) => {
          const then = linesOf(v.profile);
          const returns = then.filter((l) => !now.includes(l));
          const leaves = now.filter((l) => !then.includes(l));
          const at = new Date(v.at).toLocaleString(locale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
          return (
            <div key={v.id} data-profile-version className="mt-3 flex items-start gap-3 border-t border-[var(--hairline)] pt-3">
              <div className="min-w-0 flex-1 text-[13px] [overflow-wrap:anywhere]">
                <span className="font-medium">{t`${at} 以前`}</span>
                {v.profile.preferences && <details>
                  <summary className="cursor-pointer py-1">{t`阅读当时的画像`}</summary>
                  <p className="meet-article">{v.profile.preferences}</p>
                </details>}
                {returns.map((l) => <p key={"+" + l} className="m-0 text-[var(--ink-2)]">{t`会回来：${l}`}</p>)}
                {leaves.map((l) => <p key={"-" + l} className="m-0 text-[var(--ink-3)]">{t`会没了：${l}`}</p>)}
                {!returns.length && !leaves.length && <p className={hint + " m-0"}>{t`内容和现在一样`}</p>}
              </div>
              <Button size="sm" variant="secondary" disabled={dirty || back.isPending || (!returns.length && !leaves.length)} loading={back.isPending && back.variables === v.id} onClick={() => back.mutate(v.id)}>{t`退回这一版`}</Button>
            </div>
          );
        })}
        {back.error && <p role="alert" className={alert + " mt-2"}>{back.error.message}</p>}
      </details>
    </section>
  );
}
