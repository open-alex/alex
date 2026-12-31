import { reqJSON, webHeaders } from "./client";

interface GroupUse { answered: number; tokens: number }

/** 一个机器人在一个群里。profile_id 空着的是主机器人。 */
export interface GroupInfo {
  profile_id: string;
  connection: string;
  voice: "auto" | "only" | "other" | "silent";
  by: string;
  chat_id: string;
  name?: string;
  added_by?: "you" | "colleague";
  open: boolean;
  /** 没有 @ 它，过几分钟没人答也接话。 */
  unasked: boolean;
  /** 它的 profile 停用着。 */
  off?: boolean;
  today: GroupUse;
  week: GroupUse;
}

export interface GroupsInfo {
  /** 现在哪个群都不回答，写的是原因。 */
  problem?: string;
  /** 这几台设备上的 Claude 没有回答别人时用得上的登录，只能给本人用。 */
  his_alone: string[];
  groups: GroupInfo[];
  /** 本人登记的网段。 */
  networks: string[];
}

const call = <T>(method: string, path: string, body?: unknown) =>
  reqJSON<T>("/api/v1/groups" + path, { method, headers: webHeaders, cache: "no-store", body: body === undefined ? undefined : JSON.stringify(body) });

export const groupsApi = {
  list: () => call<GroupsInfo>("GET", ""),
  voice: ({ profile_id, chat_id, connection }: GroupInfo, mode: string) => call<GroupsInfo>("POST", "/voice", { profile_id, chat_id, connection, mode }),
  turn: ({ profile_id, chat_id }: GroupInfo, open: boolean) => call<GroupsInfo>("POST", "/switch", { profile_id, chat_id, open }),
  unasked: ({ profile_id, chat_id }: GroupInfo, on: boolean) => call<GroupsInfo>("POST", "/unasked", { profile_id, chat_id, on }),
  closeAll: () => call<GroupsInfo>("POST", "/close-all"),
  networks: (list: string[]) => call<string[]>("PUT", "/networks", list),
};
