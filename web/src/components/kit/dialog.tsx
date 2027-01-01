import { t } from "@lingui/core/macro";
import { useRef, useState, type ReactNode, type RefObject } from "react";
import { cn } from "cn";
import { AlertDialog, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from "@/components/ui/alert-dialog";
import { Dialog as Base, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Button } from "./button";
import { InDialog } from "./form";

interface Shared {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: ReactNode;
  /** One sentence: what happens, and what does not. */
  note?: ReactNode;
  children?: ReactNode;
}
const WIDTH = { sm: "sm:max-w-[440px]", md: "sm:max-w-[520px]", lg: "sm:max-w-[720px]", xl: "sm:max-w-[960px]" } as const;
/** A name, a sentence, a form and one thing to do. The content scrolls and the buttons stay. */
export function Dialog({ open, onOpenChange, title, note, children, foot, size = "md", focus, hold, className }: Shared & {
  /** The main action last */
  foot?: ReactNode; size?: keyof typeof WIDTH; /** Where the cursor goes, when it is not the first field */ focus?: RefObject<HTMLElement | null>; /** Something typed would be lost: a press beside it does not close it */ hold?: boolean; className?: string;
}) {
  return (
    <Base open={open} onOpenChange={onOpenChange}>
      <DialogContent {...(note ? {} : { "aria-describedby": undefined })} onInteractOutside={(e) => { if (hold) e.preventDefault(); }}
        onOpenAutoFocus={(e) => { if (!focus?.current) return; e.preventDefault(); focus.current.focus(); }}
        className={cn("kit max-h-[calc(100dvh-48px)] grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)_auto]", WIDTH[size], className)}>
        <DialogHeader className="pr-8 [overflow-wrap:anywhere]"><DialogTitle>{title}</DialogTitle>{note && <DialogDescription>{note}</DialogDescription>}</DialogHeader>
        <InDialog value={true}><div className="-mx-4 flex min-h-0 flex-col gap-4 overflow-y-auto px-4 py-0.5 empty:hidden">{children}</div></InDialog>
        {foot && <DialogFooter>{foot}</DialogFooter>}
      </DialogContent>
    </Base>
  );
}

/** Asks once more before something that is hard to take back. It stays open until the work is done, and if it fails it says why. */
export function Confirm({ open, onOpenChange, title, note, children, yes, no, danger, onYes, ready = true }: Shared & { yes: string; no?: string; danger?: boolean; onYes: () => void | Promise<unknown>; /** false while something in it has to be filled in first */ ready?: boolean }) {
  const [busy, setBusy] = useState(false), [failed, setFailed] = useState(""), cancel = useRef<HTMLButtonElement>(null);
  const turn = (to: boolean) => { if (!busy) { setFailed(""); onOpenChange(to); } };
  const go = async () => {
    setBusy(true); setFailed("");
    try { await onYes(); onOpenChange(false); } catch (err) { setFailed(err instanceof Error ? err.message : String(err)); } finally { setBusy(false); }
  };
  return (
    <AlertDialog open={open} onOpenChange={turn}>
      <AlertDialogContent {...(note ? {} : { "aria-describedby": undefined })} className="kit max-h-[calc(100dvh-48px)] grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)_auto] sm:max-w-[440px]!" onOpenAutoFocus={(e) => { e.preventDefault(); cancel.current?.focus(); }}>
        <AlertDialogHeader className="[overflow-wrap:anywhere]"><AlertDialogTitle>{title}</AlertDialogTitle>{note && <AlertDialogDescription>{note}</AlertDialogDescription>}</AlertDialogHeader>
        <InDialog value={true}><div className="-mx-4 flex min-h-0 flex-col gap-3 overflow-y-auto px-4 text-sm empty:hidden">{children}{failed && <p role="alert" className="text-xs text-bad">{failed}</p>}</div></InDialog>
        <AlertDialogFooter>
          <AlertDialogCancel ref={cancel} size="sm" disabled={busy}>{no ?? t`取消`}</AlertDialogCancel>
          <Button variant={danger ? "destructive" : "primary"} loading={busy} disabled={!ready} onClick={go}>{yes}</Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** From the side, for something long to read while the page stays where it is. */
export function Drawer({ open, onOpenChange, title, note, children, foot, wide }: Shared & { foot?: ReactNode; wide?: boolean }) {
  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent {...(note ? {} : { "aria-describedby": undefined })} className={cn("kit gap-0 w-full!", wide ? "sm:max-w-[820px]!" : "sm:max-w-[520px]!")}>
        <SheetHeader className="pr-12 [overflow-wrap:anywhere]"><SheetTitle>{title}</SheetTitle>{note && <SheetDescription>{note}</SheetDescription>}</SheetHeader>
        <InDialog value={true}><div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-6">{children}</div></InDialog>
        {foot && <div className="flex justify-end gap-2 border-t p-4">{foot}</div>}
      </SheetContent>
    </Sheet>
  );
}
