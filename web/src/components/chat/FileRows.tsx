import { Flex, Text } from "@/components/kit/layout";
import { Beside } from "@/components/kit/aside";
import { Row } from "@/components/kit/parts";
import { cleanFileBasename } from "./chatUtils";
import { FileTypeIcon } from "./FileTypeIcon";

/** How many lines came and went. */
export const Lines = ({ added, removed }: { added: number; removed: number }) => (
  <Flex className="shrink-0 gap-2 font-mono text-xs tabular-nums"><Text mono tone="ok">+{added}</Text><Text mono tone="bad">−{removed}</Text></Flex>
);
/** Changed files, one a row. */
export const FileRows = ({ files, at, onPick, label }: { files: { path: string; added: number; removed: number }[]; at?: number; onPick: (i: number) => void; label?: string }) => (
  <Beside label={label}>{files.map((f, i) => (
    <Row key={f.path} title={<Text clip title={f.path} className="block font-normal">{cleanFileBasename(f.path)}</Text>} lead={<FileTypeIcon path={f.path} size={14} />} value={<Lines added={f.added} removed={f.removed} />} current={i === at} onOpen={() => onPick(i)} />
  ))}</Beside>
);
