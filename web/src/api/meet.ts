import { useQuery } from "@tanstack/react-query";
import { useOwnerPage } from "./webAccess";
import { reqJSON, webHeaders, type PersonalSettings } from "./client";

export type MeetDevice = {
  id: string;
  name: string;
  state: "waiting" | "reading" | "done" | "stopped" | "late" | "failed" | "away" | "old";
  why?: string;
  thread_id?: string;
  seen?: { lines: number; total: number; talks: number; from?: number; unsure?: number; unread?: number; /** 别的 Agent 和程序写的 */ others?: number };
};

export type DraftLine = {
  section: "name" | "alex" | "who" | "nature" | "deciding" | "taste" | "craft" | "working" | "doing";
  text: string;
  replaces?: string[];
  /** 本人明说过。不是的话，是从许多事里归纳的。 */
  stated?: boolean;
  times?: number;
  basis?: { quote: string; date?: string; device?: string; project?: string }[];
};

export type Meeting = {
  state: "" | "offered" | "skipped" | "talking" | "asking" | "reading" | "writing" | "stuck" | "draft" | "done";
  thread_id?: string;
  again?: boolean;
  until?: string;
  days?: number;
  devices?: MeetDevice[];
  choices?: MeetDevice[];
  draft_id?: string;
  reviewed?: boolean;
  profile_revision?: string;
  draft?: DraftLine[];
  tucked?: string;
};

export type MeetHistory = {
  thread_id: string;
  at: string;
  state: "skipped" | "done";
  again: boolean;
  days?: number;
  devices: MeetDevice[];
};

export type MeetReview = {
  summary: MeetHistory;
  draft?: DraftLine[];
  lines?: DraftLine[];
};

export type KeptProfile = { id: string; at: string; profile: PersonalSettings };

const post = (body: unknown) => ({ method: "POST", headers: webHeaders, body: JSON.stringify(body) });

export const meetApi = {
  now: () => reqJSON<Meeting>("/api/v1/settings/meet", { headers: webHeaders, cache: "no-store" }),
  history: () => reqJSON<MeetHistory[]>("/api/v1/settings/meet?history=1", { headers: webHeaders, cache: "no-store" }),
  review: (id: string) => reqJSON<MeetReview>("/api/v1/settings/meet?review=" + encodeURIComponent(id), { headers: webHeaders, cache: "no-store" }),
  decide: (input: { action: string; thread_id?: string; draft_id?: string; devices?: string[]; days?: number; lines?: DraftLine[]; out?: string[] }) =>
    reqJSON<Meeting>("/api/v1/settings/meet", post(input)),
  versions: () => reqJSON<KeptProfile[]>("/api/v1/settings/versions", { headers: webHeaders, cache: "no-store" }),
  goBack: (id: string, revision: string) => reqJSON<PersonalSettings>("/api/v1/settings/versions", post({ id, revision })),
  look: () => reqJSON<{ name: string; face: string }>("/api/v1/settings/look", { headers: webHeaders, cache: "no-store" }),
  setFace: (face: string | Blob) =>
    reqJSON<{ name: string; face: string }>("/api/v1/settings/look", {
      method: "PUT",
      headers: { "X-Alex-Web": "1", "Content-Type": typeof face === "string" ? "text/plain" : face.type },
      body: face,
    }),
};

/** 别人的浏览器读不到，就当没有这回事。 */
export const useMeeting = () => useQuery({ queryKey: ["meet"], queryFn: meetApi.now, retry: false, staleTime: 5000 });

/** The summary lists conversations and devices, never the private draft. */
export function useMeetingHistory() {
  const owner = useOwnerPage();
  const result = useQuery({ queryKey: ["meet", "history"], queryFn: meetApi.history, enabled: owner, retry: false, staleTime: 30_000, gcTime: 0 });
  return { ...result, data: owner ? result.data : undefined };
}

export function useAlex() {
  const { data } = useQuery({ queryKey: ["look"], queryFn: meetApi.look, retry: false, staleTime: 60_000 });
  return { name: data?.name || "Alex", face: data?.face ?? "" };
}
