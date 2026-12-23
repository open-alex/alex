import type { ReactNode } from "react";

/** 现成的几个：石墨色的线，一点亮色。名字和总台认的一致。 */
export const DRAWN: Record<string, ReactNode> = {
  spark: (
    <>
      <path d="M12 4.5c.7 4.6 2.9 6.8 7.5 7.5-4.6.7-6.8 2.9-7.5 7.5-.7-4.6-2.9-6.8-7.5-7.5 4.6-.7 6.8-2.9 7.5-7.5Z" />
      <circle cx="18.4" cy="5.8" r="1.5" fill="#f59e0b" stroke="none" />
    </>
  ),
  orbit: (
    <>
      <circle cx="12" cy="12" r="3.2" fill="currentColor" stroke="none" />
      <path d="M4.6 14.6c-1.3-2.6 1-6.3 5.1-8.3s8.5-1.5 9.8 1.1-1 6.3-5.1 8.3-8.5 1.5-9.8-1.1Z" />
      <circle cx="18.9" cy="6.6" r="1.7" fill="#0ea5e9" stroke="none" />
    </>
  ),
  leaf: (
    <>
      <path d="M6 18C5 10.5 9.5 6 18.5 5.5 19 14 14.5 18.5 6 18Z" />
      <path d="M6 18 13 11" stroke="#10b981" />
    </>
  ),
  wave: (
    <>
      <path d="M4 9.5c2.7-2.7 5.3-2.7 8 0s5.3 2.7 8 0" />
      <path d="M4 15c2.7-2.7 5.3-2.7 8 0s5.3 2.7 8 0" stroke="#6366f1" />
    </>
  ),
  peak: (
    <>
      <path d="m4 18 5.5-9.5L13 14l2.2-3.2L20 18Z" />
      <circle cx="17" cy="6.5" r="1.7" fill="#ef4444" stroke="none" />
    </>
  ),
};

/** Alex 的头像：没换过是名字的头一个字。 */
export function AlexFace({ name, face, size = 22, round }: { name: string; face: string; size?: number; round?: boolean }) {
  const shape = round ? "rounded-full" : "rounded-[27%]";
  if (face.startsWith("data:image/")) {
    return <img src={face} alt="" data-alex-face="picture" style={{ width: size, height: size }} className={`shrink-0 object-cover ${shape}`} />;
  }
  return (
    <span
      aria-hidden="true"
      data-alex-face={DRAWN[face] ? face : "letter"}
      style={{ width: size, height: size, fontSize: size * 0.52 }}
      className={`inline-flex shrink-0 items-center justify-center border border-[var(--border-strong)] bg-[var(--card)] font-semibold leading-none text-[var(--ink)] ${shape}`}
    >
      {DRAWN[face] ? (
        <svg viewBox="0 0 24 24" width={size * 0.8} height={size * 0.8} fill="none" stroke="currentColor" strokeWidth={1.6} strokeLinejoin="round" strokeLinecap="round">
          {DRAWN[face]}
        </svg>
      ) : (
        Array.from(name)[0]?.toUpperCase()
      )}
    </span>
  );
}
