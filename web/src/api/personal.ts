import { reqJSON, webHeaders } from "./client";

/** The owner's own messages, read from a source on one of their devices. Apart from what the bots may see. */
export type Binding = {
  Name: string; Provider: string; LiveOnly?: boolean; Tenant: string; Account: string; Pin: string;
  HistoryDays: number; DocIDs?: string[]; Chats?: string[]; Exclude?: string[]; Calendar: boolean; Documents: boolean;
};
export type Device = { ID: string; Name: string };
export type Source = {
  ID: string; Binding: Binding; Node: string; Days: number; Updated: number; Enabled: boolean;
  Agent: boolean; Online: boolean; Gap: boolean; Problem: string; Partial?: string; Resuming?: boolean;
  /** When a live source may have missed something. From is 0 when it is not known since when. */
  Breaks?: { From: number; To: number }[];
  Coverage?: {
    Sequence: string; Head: string; HistoryPending: boolean; HistoryPages: number;
    Checking: boolean; LastCheck: number; CheckedRecords: number; NeedsDirectory: boolean;
    GapCount: number; GapFrom?: string; GapTo?: string;
  };
  Rules?: Delegation[]; Progress?: Record<string, Progress>; Called?: Record<string, string>;
};
export type Entry = {
  Review?: string; NoteID?: string; Revision?: string;
  Transfer: { ID: string; By: string; Room: string; Chat: string; Summary: string; Until: number; Receipt: string };
  Thread?: string; Due?: number; RuleID?: string; Key: string; Kind: string; ID: string; Chat: string; Sender: string; At: number;
  Text: string; Draft: string; Task: string; Metadata: boolean; Incoming: boolean;
  ChatName?: string; ChatOpen?: string; SenderName?: string; Direct?: boolean;
  /** user, bot, agent for a digital employee, other, or nothing while it is not known. Mail is what stands before the @. */
  SenderIs?: string; SenderMail?: string; App?: string; AppName?: string;
  Look?: string; Shown?: string; Cut?: boolean;
};
export type Citation = {
  Source: string; Name: string; NoteID: string; Key: string; Content: string; Object: string;
  Kind: string; Chat: string; Sender: string; Revision: string; At: number; Excerpt: string;
};
export type View = { Trial?: Trial; Profiles?: Device[]; Notes?: Citation[]; Live?: Entry[]; Incomplete?: boolean; Names?: string[]; Sources: Source[]; Devices: Device[] | null; Writer?: Writer | null; Known?: Known[] | null; Preview?: Binding; Records?: Entry[] };
export type Input = { Action: string; [name: string]: unknown };
export function request(data: Input) {
  return reqJSON<View>("/api/v1/channels/feishu/personal", {
    method: "POST", headers: webHeaders, cache: "no-store", body: JSON.stringify(data),
  });
}
export type Delegation = {
  ID: string; Label: string; Profile?: string; ProfileName: string; Tier: string; /** The only device it may go to, or any */ Executor: string;
  /** Without a conversation it is any, without a sender anybody */ Chat: string; Sender: string; Thread: string; Anchor: string; Instruction: string;
  /** What it has to be about, as the model sees it */ When?: string; Bots?: boolean;
  DelaySeconds: number; Hourly: number; Until: number; Once: boolean;
};
export type Progress = { Waiting: number; Running: number; Drafts: number; Review: number; Calls: number; /** About something else */ Passed: number; /** Over what it may do */ Capped: number; Next: number; Last: number };
/** A conversation or somebody in the archive, to pick by the name that Feishu shows. */
export type Known = { Kind: "chat" | "person"; ID: string; Name: string; Open?: string; Direct?: boolean; Is?: string; Mail?: string };
/** Who would be asked as things are now. */
export type Writer = { Node: string; Harness: string; Model: string };
export type Trial = { Writer?: Writer | null; Pin: string; At: number; Matches: number; Sample: number; Rule: Delegation };
