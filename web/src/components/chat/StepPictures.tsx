import { t } from "@lingui/core/macro";
import { use, useRef, useState } from "react";
import type { ToolRunSummary } from "@/api/client";
import { Dialog } from "@/components/kit/dialog";
import { DeviceFile, TurnOf } from "./DeviceFile";
import { useDevicePicture } from "./devicePictures";
import "./step-pictures.css";

type Seen = { id: string; name?: string; turn?: string };

/** 几步里看过的图，按先后。 */
export const picturesOf = (steps: ToolRunSummary[]): Seen[] =>
  steps.flatMap((step) => (step.pictures ?? []).map((picture) => ({ ...picture, turn: step.session_id })));

/** 看过的图排成一行，放不下就横着滑，点一张看大的。 */
export function StepPictures({ steps }: { steps: ToolRunSummary[] }) {
  const pictures = picturesOf(steps);
  if (!pictures.length) return null;
  return (
    <div className="ax-shots" data-step-pictures>
      {pictures.map((picture, i) => <Shot key={i} {...picture} name={picture.name || t`截图 ${i + 1}`} />)}
    </div>
  );
}

function Shot({ id, name, turn }: Seen & { name: string }) {
  const here = use(TurnOf), session = turn || here, path = "alex-picture:" + id;
  const box = useRef<HTMLButtonElement>(null);
  const { picture, why } = useDevicePicture(session, path, box), src = picture?.src;
  const [open, setOpen] = useState(false);
  return (
    <>
      <button ref={box} type="button" className="ax-shot" data-state={src ? "ready" : why === undefined ? "loading" : "failed"} disabled={!src} title={why || name} aria-label={t`放大 ${name}`} onClick={() => setOpen(true)}>
        {src ? <img src={src} alt={name} /> : <span>{why === undefined ? t`正在取…` : why || name}</span>}
      </button>
      {open && (
        <Dialog open onOpenChange={setOpen} title={name} size="view" foot={<TurnOf value={session}><DeviceFile foot path={path} /></TurnOf>}>
          <img src={src} alt={name} className="mx-auto my-0 block h-auto max-h-[75dvh] w-auto max-w-full" />
        </Dialog>
      )}
    </>
  );
}
