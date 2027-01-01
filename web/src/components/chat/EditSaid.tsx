import { t } from "@lingui/core/macro";
import { useLayoutEffect, useRef, useState } from "react";
import type { MessageInfo } from "@/api/client";
import { extractDeltaBlock } from "@/components/chat/chatUtils";
import { Files } from "@/components/home/Bubble";
import { Spin } from "@/components/look/Fold";
import { newNumber, sendOnEnter } from "@/lib/composer";
import { Button } from "@/components/kit/button";
import "./edit-said.css";

/** 说过的一句就在原处改了重发。没送到时字还在这里，再按一次还是同一句，不会做两遍。 */
export function EditSaid({ said, busy, onSend, onClose }: {
  said: MessageInfo;
  /** 有一轮正在做，发送会先停下它。 */
  busy: boolean;
  onSend: (text: string, number: string) => Promise<void>;
  onClose: () => void;
}) {
  const [text, setText] = useState(() => extractDeltaBlock(said.Content).clean);
  const [state, setState] = useState<{ sending?: boolean; why?: string }>({});
  const box = useRef<HTMLTextAreaElement>(null);
  const last = useRef({ text: "", number: "" });
  useLayoutEffect(() => {
    const el = box.current!;
    el.focus({ preventScroll: true });
    el.setSelectionRange(el.value.length, el.value.length);
  }, []);
  useLayoutEffect(() => {
    const el = box.current!;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [text]);
  const send = async () => {
    const words = text.trim();
    if (!words || state.sending) return;
    if (last.current.text !== words) last.current = { text: words, number: newNumber() };
    setState({ sending: true });
    try {
      await onSend(words, last.current.number);
      onClose();
    } catch (e) {
      setState({ why: e instanceof Error ? e.message : String(e) });
    }
  };
  const enter = sendOnEnter(() => void send());
  return (
    <form className="ax-edit" data-edit-said aria-label={t`改了重发`} onSubmit={(e) => { e.preventDefault(); void send(); }}>
      <textarea ref={box} rows={1} value={text} readOnly={state.sending} aria-label={t`改这句话`} onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && !e.nativeEvent.isComposing && !state.sending) {
            e.preventDefault();
            e.stopPropagation();
            onClose();
          } else enter(e);
        }} />
      <Files files={said.Attachments} />
      <div className="ax-edit-foot">
        <p role={state.why ? "alert" : undefined} className={state.why ? "hm-bad" : undefined}>
          {state.why ?? (busy ? t`发送会先停下正在做的。这句之后的对话作废，改过的文件不还原。` : t`这句之后的对话作废，改过的文件不还原。`)}
        </p>
        <Button disabled={state.sending} onClick={onClose}>{t`取消`}</Button>
        <Button type="submit" variant="primary" disabled={state.sending || !text.trim()}>{state.sending && <Spin />}{t`发送`}</Button>
      </div>
    </form>
  );
}
