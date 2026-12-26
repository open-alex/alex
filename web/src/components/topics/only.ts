import { useLocation, useSearch } from "wouter";
import { HOME } from "@/components/shell/pages";

/** 只看一件事，写在总台的地址里：刷新、后退都对得上，点总台就看全部。写的是那件事里一条对话的编号，没有就是空的。 */
export function useOnly() {
  const [pathname] = useLocation();
  const search = useSearch();
  return (pathname === HOME && new URLSearchParams(search).get("topic")) || "";
}
export const onlyPath = (topic: string) => `${HOME}?topic=${encodeURIComponent(topic)}`;
