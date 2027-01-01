import { useEffect } from "react";
import { queryOptions, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type ToolRunSummary } from "@/api/client";
import { isRunningStatus } from "@/components/chat/LiveExecutionTimeline";

/** 取过的一直留着，换了地方、收起再打开都不用再等。 */
const textOf = (id = "") => queryOptions({
  queryKey: ["step", id], queryFn: ({ signal }) => api.step(id, signal), staleTime: Infinity, gcTime: Infinity,
  networkMode: "always", // 断网时也去读，读不到就写没读到，不会一直写正在读取
});

/** 做完的一步，命令的输出、交给工具的内容点开才取。step 是取到以后的样子，还没取到时 more 照旧是 true。 */
export function useStepText(step: ToolRunSummary, open: boolean) {
  const qc = useQueryClient(), { id, more } = step;
  const read = useQuery({ ...textOf(id), enabled: open && !!more });
  // 一直开着看到它做完的，手上这份就是全的。这一轮结束后对话里不再带着它。
  const whole = open && !!id && !more && !isRunningStatus(step.status);
  useEffect(() => { if (whole) qc.setQueryData(textOf(id).queryKey, step); }, [whole, qc, id, step]);
  return {
    step: more && read.data ? { ...step, more: false, input_preview: read.data.input_preview, output_preview: read.data.output_preview } : step,
    failed: read.isError && !read.isFetching,
    read: () => void read.refetch(),
    /** 鼠标移上来就先取，点开时多半已经到了。 */
    soon: () => { if (more) void qc.prefetchQuery(textOf(id)); },
  };
}
