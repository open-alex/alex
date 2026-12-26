import { useRef, useState, type DragEvent } from "react";

/** 文件拖进来：over 是正拖在上面，handlers 挂在能松手的那一块上。 */
export function useDrop(onFiles: (files: FileList) => void) {
  const [over, setOver] = useState(false);
  const depth = useRef(0);
  const withFiles = (then: () => void) => (e: DragEvent<HTMLElement>) => {
    if (!Array.from(e.dataTransfer.types).includes("Files")) return;
    e.preventDefault();
    then();
  };
  const handlers = {
    onDragEnter: withFiles(() => {
      depth.current += 1;
      setOver(true);
    }),
    onDragOver: withFiles(() => {}),
    onDragLeave: withFiles(() => {
      depth.current = Math.max(0, depth.current - 1);
      if (depth.current === 0) setOver(false);
    }),
    onDrop: (e: DragEvent<HTMLElement>) => {
      e.preventDefault();
      depth.current = 0;
      setOver(false);
      if (e.dataTransfer.files?.length > 0) onFiles(e.dataTransfer.files);
    },
  };
  return { over, handlers };
}
