import { useQuery } from "@tanstack/react-query";
import { reqJSON, webHeaders, type PersonalSettings } from "./client";

export type MeetDevice = {
  id: string;
  name: string;
  state: "waiting" | "reading" | "done" | "stopped" | "late" | "failed" | "away" | "old";
  why?: string;
  thread_id?: string;
  seen?: { lines: number; total: number; talks: number; from?: number; unsure?: number; unread?: number };
};

export type DraftLine = {
  section: "name" | "alex" | "doing" | "working" | "project";
  text: string;
  project?: string;
  replaces?: string;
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
  draft?: DraftLine[];
  tucked?: string;
};

export type KeptProfile = { id: string; at: string; profile: PersonalSettings };

const post = (body: unknown) => ({ method: "POST", headers: webHeaders, body: JSON.stringify(body) });

export const meetApi = {
  now: () => reqJSON<Meeting>("/api/v1/settings/meet", { headers: webHeaders, cache: "no-store" }),
  decide: (input: { action: string; devices?: string[]; days?: number; lines?: DraftLine[]; out?: string[] }) =>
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

export function useAlex() {
  const { data } = useQuery({ queryKey: ["look"], queryFn: meetApi.look, retry: false, staleTime: 60_000 });
  return { name: data?.name || "Alex", face: data?.face ?? "" };
}
