import { reqJSON, webHeaders } from "./client";

/** The owner's own messages, read from a source on one of their devices. Apart from what the bots may see. */
export type Binding = {
  Name: string; Provider: string; LiveOnly?: boolean; Tenant: string; Account: string; Pin: string;
  HistoryDays: number; DocIDs?: string[]; Chats?: string[]; Exclude?: string[]; Calendar: boolean; Documents: boolean;
};
/** The app that a source reads. Marks are what it can tell of a message: that it calls the owner, or was written to him alone. */
export type App = { ID: string; Name: string; Marks?: ("to_me" | "private")[] };
export type Device = { ID: string; Name: string };
export type Source = {
  App: App; ID: string; Binding: Binding; Node: string; Days: number; Updated: number; Enabled: boolean;
  Agent: boolean; Online: boolean; Gap: boolean; Problem: string; Partial?: string; Resuming?: boolean;
  /** When a live source may have missed something. From is 0 when it is not known since when. */
  Breaks?: { From: number; To: number }[];
  Coverage?: {
    Sequence: string; Head: string; HistoryPending: boolean; HistoryPages: number;
    Checking: boolean; LastCheck: number; CheckedRecords: number; NeedsDirectory: boolean;
    GapCount: number; GapFrom?: string; GapTo?: string;
  };
  Watch?: Watch; Called?: Record<string, string>;
};
export type Entry = {
  Review?: string; NoteID?: string; Revision?: string;
  Transfer: { ID: string; By: string; Room: string; Chat: string; Summary: string; Until: number; Receipt: string };
  Thread?: string; Key: string; Kind: string; ID: string; Chat: string; Sender: string; At: number;
  Text: string; Draft: string; Task: string; Metadata: boolean; Incoming: boolean;
  ChatName?: string; ChatOpen?: string; SenderName?: string; Direct?: boolean; ToMe?: boolean; Private?: boolean;
  /** user, bot, agent for a digital employee, other, or nothing while it is not known. Mail is what stands before the @. */
  SenderIs?: string; SenderMail?: string; App?: string; AppName?: string;
  Look?: string; Shown?: string; Cut?: boolean;
};
export type Citation = {
  Source: string; Name: string; NoteID: string; Key: string; Content: string; Object: string;
  Kind: string; Chat: string; Sender: string; Revision: string; At: number; Excerpt: string;
};
export type View = { Matters?: Matter[] | null; /** How often a model was asked today */ Asked?: number; Notes?: Citation[]; Live?: Entry[]; Incomplete?: boolean; Names?: string[]; Sources: Source[]; Devices: Device[] | null; Writer?: Writer | null; Known?: Known[] | null; Preview?: Binding; Records?: Entry[] };
export type Input = { Action: string; [name: string]: unknown };
export function request(data: Input) {
  return reqJSON<View>("/api/v1/channels/feishu/personal", {
    method: "POST", headers: webHeaders, cache: "no-store", body: JSON.stringify(data),
  });
}
/** What a model goes through for the owner. */
export type Watch = { At?: boolean; Direct?: boolean; Rooms?: Room[] };
export type Room = { Chat: string; Want?: string };
/** One thing somebody wants of the owner or tells him, over as many messages as it took. */
export type Matter = {
  App: App; /** Opens the conversation in its app */ Link?: string;
  ID: string; Source: string; Kind: "at" | "dm" | "room"; Title: string; Need: boolean; Failed?: boolean; At: number;
  /** What he could answer. When names the decision behind it, if there is one to take. */
  Replies?: { When: string; Text: string }[] | null; Messages: Entry[];
};
/** A conversation or somebody in the archive, to pick by the name that Feishu shows. */
export type Known = { Kind: "chat" | "person"; ID: string; Name: string; Open?: string; Direct?: boolean; Is?: string; Mail?: string };
/** Who would be asked as things are now. */
export type Writer = { Node: string; Harness: string; Model: string };
