export type Note = {
  id: string; private?: boolean; parent?: string; author: string; body: string; owner: boolean; resolved: boolean;
  quote?: string; anchor: number; created: number;
};
export type Link = { id: string; version: number; writable: boolean; expires: number };
export type PlanElement = {
  tag?: string; text?: string; class?: string; href?: string; open?: boolean; children?: PlanElement[];
};
export type Plan = {
  format: "markdown" | "html"; layout?: PlanElement[];
  title: string; content: string; version: number; latest: number; created: number;
  thread?: string; thread_title?: string; message?: string; project?: string; notes: Note[]; writable: boolean; links?: Link[];
};

const id = location.pathname.match(/^\/plans\/([\w-]+)$/)?.[1];
export const owner = !!id;
const endpoint = id ? "/api/v1/plans/" + id : "/api/v1/plan-review";
const token = location.hash.slice(1);
if (!owner) window.addEventListener("hashchange", () => location.reload());

export async function request<T>(action?: object, version?: number): Promise<T> {
  const response = await fetch(endpoint + (version ? "?version=" + version : ""), {
    method: action ? "POST" : "GET", credentials: owner ? "same-origin" : "omit",
    redirect: "error", cache: "no-store",
    headers: { "Content-Type": "application/json", ...(owner ? { "X-Alex-Web": "1" } : { "X-Alex-Review": token }) },
    body: action ? JSON.stringify(action) : undefined,
  });
  if (!response.ok) throw new Error(String(response.status));
  return response.json();
}
