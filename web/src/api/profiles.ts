import { reqJSON, webHeaders, type FeishuRegisterPollResponse, type FeishuRegisterStartResponse } from "./client";

export interface ProfileTool { service: string; tool: string; digest: string; changes: boolean }
export interface ProfileItem { id: string; name: string }
export interface ProfileModel { harness: string; model: string }

/** 有版本、能退回的那些内容。 */
export interface ProfileContent {
  name: string;
  solves: string;
  not_for: string;
  style: string;
  skills: string[];
  tools: ProfileTool[];
  repos: ProfileItem[];
  docs: ProfileItem[];
  code_details: boolean;
  wait_minutes: number;
  devices: ProfileItem[];
  models: ProfileModel[];
}

export const blankProfile: ProfileContent = { name: "", solves: "", not_for: "", style: "", skills: [], tools: [], repos: [], docs: [], code_details: false, wait_minutes: 3, devices: [], models: [] };

/** style_of 和 sources_of 填另一份的编号就是沿用它，填 own 就是分开，留空不变。 */
export interface ProfileDraft extends ProfileContent { base: number; style_of: string; sources_of: string }

export interface ProfileBotState {
  app_id: string;
  brand: string;
  state: "off" | "waiting" | "connecting" | "connected" | "failed";
  problem?: string;
}

export interface ProfileInfo extends ProfileContent {
  id: string;
  enabled: boolean;
  revision: number;
  updated_at: string;
  style_with: ProfileItem[];
  sources_with: ProfileItem[];
  bot?: ProfileBotState;
}

/** style_with 和 sources_with 是当时和谁共用，back_ 开头的是现在退回去会和谁共用。 */
export interface ProfileVersion extends ProfileContent {
  revision: number;
  at: string;
  style_with: ProfileItem[];
  sources_with: ProfileItem[];
  back_style_with: ProfileItem[];
  back_sources_with: ProfileItem[];
}

/** 上一个版本手写在文件里、升级后没有接上的机器人。 */
export interface OldBot { name: string; app_id: string }

function call<T>(method: string, path = "", body?: unknown) {
  return reqJSON<T>("/api/v1/profiles" + path, { method, headers: webHeaders, cache: "no-store", body: body === undefined ? undefined : JSON.stringify(body) });
}
const at = (id: string) => "/" + encodeURIComponent(id);

export const profilesApi = {
  list: () => call<ProfileInfo[]>("GET"),
  create: (draft: ProfileDraft) => call<{ id: string }>("POST", "", draft),
  save: (id: string, draft: ProfileDraft) => call<ProfileInfo[]>("PUT", at(id), draft),
  versions: (id: string) => call<ProfileVersion[]>("GET", at(id) + "/versions"),
  goBack: (id: string, base: number, revision: number) => call<ProfileInfo[]>("POST", at(id) + "/return", { base, revision }),
  enable: (id: string, on: boolean) => call<ProfileInfo[]>("PUT", at(id) + "/enabled", on),
  remove: (id: string) => call<ProfileInfo[]>("DELETE", at(id)),
  oldBots: () => call<OldBot[]>("GET", "/old-bots"),
  dismissOldBot: (app: string) => call<ProfileInfo[]>("DELETE", "/old-bots" + at(app)),
  scan: (id: string) => call<FeishuRegisterStartResponse>("POST", at(id) + "/bot"),
  scanned: (id: string, session: string) => call<FeishuRegisterPollResponse>("GET", `${at(id)}/bot/${encodeURIComponent(session)}`),
};
