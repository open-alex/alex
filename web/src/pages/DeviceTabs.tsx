import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import { pageOf } from "@/components/shell/pages";

export function DeviceTabs({ active }: { active: "/nodes" | "/repositories" }) {
  return (
    <nav aria-label={t`设备视图`} className="flex w-fit rounded-lg bg-[var(--fill)] p-0.5">
      {["/nodes", "/repositories"].map((path) => (
        <Link key={path} href={path} aria-current={active === path ? "page" : undefined}
          className="rounded-md px-4 py-1.5 text-[13px] text-[var(--ink-2)] aria-[current=page]:bg-[var(--surface)] aria-[current=page]:font-medium aria-[current=page]:text-[var(--ink)] aria-[current=page]:shadow-sm">
          {pageOf(path).name}
        </Link>
      ))}
    </nav>
  );
}
