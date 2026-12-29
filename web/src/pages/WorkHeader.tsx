import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { Activity, ListChecks, Plus } from "lucide-react";
import { Link } from "wouter";
import { NewMission } from "@/components/MissionActions";
import { usePhone } from "@/components/look/Look";
import { PageHead } from "@/components/shell/PageHead";
import { Button } from "@/components/affect/button-clean";
import { useMissionPages } from "@/lib/useMissionPages";
import "./workspace.css";

export function WorkHeader({
  view,
  children,
  listUrl = "/missions",
}: {
  view: "overview" | "list" | "detail";
  children?: ReactNode;
  listUrl?: string;
}) {
  const [create, setCreate] = useState(false);
  const { total } = useMissionPages();
  const phone = usePhone();
  // 桌面和标题在同一行，手机上另起一行，占满宽好按。
  const views = (
    <nav aria-label={t`事项视图`} className="ws-views">
      <Link
        href="/progress"
        aria-current={view === "overview" ? "page" : undefined}
      >
        <Activity size={15} />{t`进度概览`}</Link>
      <Link
        href={listUrl}
        aria-current={view === "list" ? "page" : undefined}
      >
        <ListChecks size={15} />{t`全部事项`}{" "}<span aria-hidden data-mission-total>{total}</span>
      </Link>
    </nav>
  );
  return (
    <>
      <PageHead path="/progress" note={!phone && views}>
        {children}
        <Button
          variant="secondary"
          size="sm"
          icon={<Plus size={15} />}
          onClick={() => setCreate(true)}
        >{t`新建事项`}</Button>
      </PageHead>
      {phone && views}
      {create && <NewMission onClose={() => setCreate(false)} />}
    </>
  );
}
