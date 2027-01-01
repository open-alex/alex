import { t } from "@lingui/core/macro";
import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState, type ButtonHTMLAttributes, type CSSProperties, type KeyboardEvent, type PointerEvent, type ReactNode, type RefObject } from "react";
import { useStays } from "@/components/look/Fold";
import { Icon, type IconName } from "@/components/look/Icon";
import { LookPortal, usePhone } from "@/components/look/Look";

interface Props {
  open: boolean;
  onClose: () => void;
  /** 从哪个按钮点开的，菜单就挨着它，关上时焦点回到它。 */
  anchor: RefObject<HTMLElement | null>;
  title: string;
  /** 里面能写字的是 dialog，只有选项的是 menu。 */
  role?: "menu" | "dialog";
  wide?: boolean;
  /** 手机上不写标题，只留拖的那一道。选项自己就说得清。 */
  bare?: boolean;
  children: ReactNode;
}

/** 在选单里，还是在能写字的小窗里。读屏听到的不一样。 */
const InMenu = createContext(true);

/** 选单：桌面挨着按钮浮出来，手机是从下面拉上来的抽屉。 */
export function Menu(props: Props) {
  const phone = usePhone();
  const { role = "menu" } = props;
  const children = <InMenu value={role === "menu"}>{props.children}</InMenu>;
  return phone ? <Sheet {...props} className="pop-rsheet"><div className="hm-menu" {...(role === "menu" && { role, "aria-label": props.title })}>{children}</div></Sheet> : <Pop {...props} role={role}>{children}</Pop>;
}

const inside = (box: HTMLElement) => [...box.querySelectorAll<HTMLElement>(":is(button, input, a[href]):not(:disabled, [aria-disabled=true])")].filter((el) => !el.closest("[inert]"));

/** 上下键在选项里走，Tab 不走出去，Esc 关上。 */
export function useKeys(box: RefObject<HTMLElement | null>, onClose: () => void, role: "menu" | "dialog") {
  return (e: KeyboardEvent) => {
    // 从里面又打开的小窗挂在别处，它的按键自己管：按一下 Esc 只关最上面那层。
    if (e.defaultPrevented || !box.current!.contains(e.target as Node)) return;
    const all = inside(box.current!), items = all.filter((el) => el.matches(".mi")), typing = (e.target as Element).matches("input");
    const step = (list: HTMLElement[], by: number) => list[(list.indexOf(document.activeElement as HTMLElement) + by + list.length + (by < 0 && !list.includes(document.activeElement as HTMLElement) ? 1 : 0)) % list.length]?.focus();
    if (e.key === "Escape" || (e.key === "Tab" && role === "menu")) onClose();
    else if (e.key === "ArrowDown") step(items, 1);
    else if (e.key === "ArrowUp") step(items, -1);
    else if (e.key === "Home" && !typing) items[0]?.focus();
    else if (e.key === "End" && !typing) items.at(-1)?.focus();
    else if (e.key === "Tab") step(all, e.shiftKey ? -1 : 1);
    else return;
    e.preventDefault();
    e.stopPropagation();
  };
}

/** 打开时焦点进来，关上时回到原来的按钮。 */
export function useFocus(open: boolean, box: RefObject<HTMLElement | null>, anchor: RefObject<HTMLElement | null>) {
  const was = useRef(false);
  useLayoutEffect(() => {
    if (open) (box.current?.querySelector<HTMLElement>("[data-first], .mi[aria-checked=true]") ?? box.current?.querySelector<HTMLElement>(".mi") ?? box.current)?.focus({ preventScroll: true });
    else if (was.current && (document.activeElement === document.body || box.current?.contains(document.activeElement))) anchor.current?.focus({ preventScroll: true });
    was.current = open;
    // 菜单和抽屉一直是同一个，换的只有开没开着。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);
}

/** 点到外面、窗口变了大小，就关上。 */
export function useOutside(open: boolean, box: RefObject<HTMLElement | null>, anchor: RefObject<HTMLElement | null>, onClose: () => void) {
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    if (!open) return;
    const out = (e: Event) => {
      const to = e.target as Node;
      if (!box.current?.contains(to) && !anchor.current?.contains(to)) close.current();
    };
    const shut = () => close.current();
    document.addEventListener("pointerdown", out, true);
    window.addEventListener("resize", shut);
    return () => {
      document.removeEventListener("pointerdown", out, true);
      window.removeEventListener("resize", shut);
    };
  }, [open, box, anchor]);
}

function Pop({ open, onClose, anchor, title, role = "menu", wide, children }: Props) {
  const stays = useStays(open, 110);
  return stays && <LookPortal><PopBox {...{ open, onClose, anchor, title, role, wide, children }} /></LookPortal>;
}

function PopBox({ open, onClose, anchor, title, role, wide, children }: Props & { role: "menu" | "dialog" }) {
  const box = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState<CSSProperties>({ left: 0, top: 0 });
  const [end, setEnd] = useState(false);
  useLayoutEffect(() => {
    const place = () => {
      const from = anchor.current?.getBoundingClientRect();
      if (!from || !box.current) return;
      const width = box.current.offsetWidth, up = from.top > innerHeight / 2;
      const right = from.left + width > innerWidth - 12 || !!anchor.current!.closest(".r");
      setEnd(right);
      // 上下都放不下整张菜单，就挨在旁边往上挪，不让最后几项藏在里面。能写字、会变长的那种不挪。
      const tall = box.current.scrollHeight + 2;
      if (role === "menu" && tall > (up ? from.top : innerHeight - from.bottom) - 20 && from.right + 6 + width <= innerWidth - 12)
        return setAt({ left: from.right + 6, top: Math.max(12, Math.min(from.top, innerHeight - tall - 12)), maxHeight: innerHeight - 24 });
      setAt({
        left: Math.max(12, Math.min(right ? from.right - width : from.left, innerWidth - width - 12)),
        ...(up ? { bottom: innerHeight - from.top + 8, maxHeight: from.top - 20 } : { top: from.bottom + 8, maxHeight: innerHeight - from.bottom - 20 }),
      });
    };
    place();
    const seen = new ResizeObserver(place);
    seen.observe(box.current!);
    return () => seen.disconnect();
  }, [anchor, role]);
  useFocus(open, box, anchor);
  useOutside(open, box, anchor, onClose);
  const keys = useKeys(box, onClose, role);
  return (
    <div ref={box} className={`pop hm-menu ${wide ? "wide" : ""}`} role={role} aria-label={title} tabIndex={-1} data-side={"bottom" in at ? "top" : "bottom"} data-align={end ? "end" : "start"} inert={!open} onKeyDown={keys}
      style={{ ...at, ...(!open && { opacity: 0, transition: "opacity .11s" }) }}>
      <div className="pop-h">{title}</div>
      {children}
    </div>
  );
}

/** 手机上从下面拉上来的一张。往下拖、点外面、点叉都能关。 */
export function Sheet({ open, ...rest }: Omit<Props, "wide"> & { className?: string }) {
  const stays = useStays(open, 340);
  return stays && <LookPortal><SheetBox open={open} {...rest} /></LookPortal>;
}

function SheetBox({ open, onClose, anchor, title, role = "menu", className = "", bare, children }: Omit<Props, "wide"> & { className?: string }) {
  const box = useRef<HTMLDivElement>(null);
  const [up, setUp] = useState(false);
  useLayoutEffect(() => {
    // 先按收着的样子画一次，才有得滑。
    void box.current!.offsetHeight;
    setUp(open);
  }, [open]);
  useFocus(up, box, anchor); // 收着的时候看不见，焦点进不去
  const keys = useKeys(box, onClose, role === "menu" && className ? "menu" : "dialog");
  const from = useRef<number>(undefined);
  const drag = {
    onPointerDown: (e: PointerEvent<HTMLElement>) => {
      if ((e.target as Element).closest("button")) return;
      from.current = e.clientY;
      e.currentTarget.setPointerCapture(e.pointerId);
      box.current!.dataset.dragging = "true";
    },
    onPointerMove: (e: PointerEvent<HTMLElement>) => {
      if (from.current !== undefined) box.current!.style.transform = `translateY(${Math.max(0, e.clientY - from.current)}px)`;
    },
    onPointerUp: (e: PointerEvent<HTMLElement>) => {
      if (from.current === undefined) return;
      const by = e.clientY - from.current;
      from.current = undefined;
      box.current!.dataset.dragging = "false";
      box.current!.style.transform = "";
      if (by > 90) onClose();
    },
  };
  return (
    <>
      <button type="button" className="rsheet-scrim" data-layer="sheet" data-open={up} aria-label={t`关闭`} tabIndex={-1} onClick={onClose} />
      <div ref={box} className={`rsheet ${className}`} role="dialog" aria-modal="true" aria-label={title} tabIndex={-1} data-layer="sheet" data-open={up} inert={!open} onKeyDown={keys}>
        <div className="rsheet-grab" {...drag} onPointerCancel={drag.onPointerUp}><span className="rsheet-grab-pill" /></div>
        {!bare && (
          <div className="rsheet-head" {...drag} onPointerCancel={drag.onPointerUp}>
            <b>{title}</b>
            <button type="button" className="mob-ibtn glass" aria-label={t`关闭`} onClick={onClose}><Icon name="x" /></button>
          </div>
        )}
        <div className="rsheet-body">{children}</div>
      </div>
    </>
  );
}

/** 菜单里的一项。写了 on 就是几样里选一样，打着勾的是现在的；写了 value 就是还有下一层。点不了的不用 disabled：正点着的那项等结果时灰一下，焦点就丢了，Esc 也关不上。 */
export function Item({ icon, name, sub, value, on, tone, onPick, disabled, ...rest }: {
  icon?: IconName | ReactNode;
  name: ReactNode;
  sub?: ReactNode;
  value?: ReactNode;
  on?: boolean;
  tone?: "danger";
  onPick: () => void;
} & Omit<ButtonHTMLAttributes<HTMLButtonElement>, "name" | "value">) {
  const inMenu = useContext(InMenu);
  return (
    <button type="button" className={`mi opt ${tone ?? ""}`} role={on === undefined ? (inMenu ? "menuitem" : undefined) : inMenu ? "menuitemradio" : "radio"} aria-checked={on} aria-disabled={disabled || undefined} tabIndex={-1} onClick={disabled ? undefined : onPick} {...rest}>
      <span className="mi-icon-slot">{typeof icon === "string" ? <Icon name={icon as IconName} /> : icon}</span>
      <span className="ot"><b className="ell">{name}</b>{sub && <small>{sub}</small>}</span>
      {value !== undefined && <><span className="r">{value}</span><Icon name="chev" className="xs" /></>}
      {on !== undefined && <Icon name="check" className="ck" />}
    </button>
  );
}
/** 选单里能搜的那一格。first 是一打开就能写，手机上会弹出键盘，不用。 */
export const Seek = ({ value, onChange, placeholder, first }: { value: string; onChange: (value: string) => void; placeholder: string; first?: boolean }) => (
  <div className="input-wrap hm-seek">
    <Icon name="search" className="xs" />
    <input data-first={first ? "" : undefined} placeholder={placeholder} value={value} onChange={(e) => onChange(e.target.value)} />
    {value && <button type="button" className="ibtn sm" aria-label={t`清除搜索`} onClick={() => onChange("")}><Icon name="x" className="xs" /></button>}
  </div>
);
export const Line = () => <hr className="msep" />;
export const Head = ({ children }: { children: ReactNode }) => <div className="pop-h">{children}</div>;
export const Note = ({ foot, children }: { foot?: boolean; children: ReactNode }) => <p className={"hm-note" + (foot ? " is-foot" : "")}>{children}</p>;
