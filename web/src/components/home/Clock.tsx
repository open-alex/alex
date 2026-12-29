import { useEffect, useState } from "react";
import { formatTurnDuration } from "@/components/chat/chatUtils";

/** 做了多久，一秒走一下。brief 写成「6s」「4m 40s」，给一行命令用。 */
export function Clock({ since, className = "num", brief }: { since: string; className?: string; brief?: boolean }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  const s = Math.max(0, Math.floor((now - Date.parse(since)) / 1000));
  if (brief) return <span className={className} data-now>{formatTurnDuration(s * 1000)}</span>;
  const two = (n: number) => String(n).padStart(2, "0");
  return <span className={className} data-now>{s < 3600 ? `${Math.floor(s / 60)}:${two(s % 60)}` : `${Math.floor(s / 3600)}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}`}</span>;
}
