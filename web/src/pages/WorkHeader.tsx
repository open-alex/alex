import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { Activity, ListChecks, Plus } from "lucide-react";
import { Link, useLocation } from "wouter";
import { NewMission } from "@/components/MissionActions";
import { usePhone } from "@/components/look/Look";
import { pageAt } from "@/components/shell/pages";
import { PageHead } from "@/components/shell/PageHead";
import { Button } from "@/components/affect/button-clean";
import { api } from "@/api/client";
import "./workspace.css";

type View = "overview" | "list" | "detail";
/** 桌面和标题在同一行，手机上在页面最上面占满宽，好按。 */
function Views({ view }: { view: View }) {
  const total = useQuery({ queryKey: ["results", "count"], queryFn: api.resultCount }).data;
  return (
    <nav aria-label={t`事项视图`} className="ws-views">
      <Link
        href="/progress"
        aria-current={view === "overview" ? "page" : undefined}
      >
        <Activity size={15} />{t`进度概览`}</Link>
      <Link
        href="/results"
        aria-current={view !== "overview" ? "page" : undefined}
      >
        <ListChecks size={15} />{t`全部事项`}{" "}<span aria-hidden data-result-total>{total}</span>
      </Link>
    </nav>
  );
}
export const PhoneViews = ({ view }: { view: View }) => usePhone() && <Views view={view} />;

export function WorkHeader({
  view,
  children,
}: {
  view: View;
  children?: ReactNode;
}) {
  const [create, setCreate] = useState(false);
  const phone = usePhone();
  const [pathname] = useLocation();
  return (
    <>
      <PageHead path={pageAt(pathname).path} note={!phone && <Views view={view} />}>
        {children}
        <Button
          variant="secondary"
          size="sm"
          icon={<Plus size={15} />}
          onClick={() => setCreate(true)}
        >{t`新建事项`}</Button>
      </PageHead>
      {create && <NewMission onClose={() => setCreate(false)} />}
    </>
  );
}
