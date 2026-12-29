import { t } from "@lingui/core/macro";
import { LogOut } from "lucide-react";
import { useSignedIn } from "@/api/webAccess";
import { Item, Line } from "@/components/look/Menu";
import { leave } from "@/shell/RemoteAccess";

/** 菜单里的退出登录，桌面在头像里，手机在「更多」里。没登录的不用退，登录过期的在顶上重新登录。 */
export function SignOut({ onPick }: { onPick: () => void }) {
  if (!useSignedIn()) return null;
  return (
    <>
      <Line />
      <Item icon={<LogOut className="i sm" aria-hidden="true" />} name={t`退出登录`} onPick={() => {
        onPick();
        void leave();
      }} />
    </>
  );
}
