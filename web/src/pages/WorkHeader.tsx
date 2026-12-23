import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { Activity, ListChecks, Plus } from "lucide-react";
import { Link } from "wouter";
import { NewMission } from "@/components/MissionActions";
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
  return (
    <>
      <div className="ws-title">
        <h1>{t`事项`}</h1>
        <div className="flex items-center gap-2">
          {children}
          <Button
            variant="secondary"
            size="sm"
            icon={<Plus size={15} />}
            onClick={() => setCreate(true)}
          >{t`新建事项`}</Button>
        </div>
      </div>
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
      {create && <NewMission onClose={() => setCreate(false)} />}
    </>
  );
}
