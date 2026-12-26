import type { ReactNode } from "react";
import { Link } from "wouter";
import { Icon } from "@/components/look/Icon";
import { pageOf } from "./pages";

/** 每一页顶上那一条：叫什么，右边是这一页能做的。图标、名字和菜单、标签上的是同一份；收在设置里的页，前面写着设置，点了回去。 */
export function PageHead({ path, name, note, children }: { path: string; /** 比菜单上写得全一点的名字 */ name?: string; note?: ReactNode; children?: ReactNode }) {
  const page = pageOf(path), up = page.under && pageOf(page.under);
  return (
    <header className="page-head">
      <div className="page-name">
        {up ? <Link href={up.path} className="page-up"><Icon name={up.icon} className="alex-line-icon" />{up.name}<Icon name="chev" className="alex-line-icon" /></Link>
          : <Icon name={page.icon} className="alex-line-icon" />}
        <h1>{name ?? page.name}</h1>
        {note}
      </div>
      {children && <div className="page-acts">{children}</div>}
    </header>
  );
}
