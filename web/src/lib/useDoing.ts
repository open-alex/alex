import { useMutation } from "@tanstack/react-query";
import { toast } from "@/components/shell/Toast";

/** 一次只做一件，按钮在做完之前不再接。 */
export function useDoing() {
  const run = useMutation({
    mutationFn: async ({ work }: { work: () => Promise<unknown>; done?: string; id?: string }) => { await work(); },
    onSuccess: (_, { done }) => { if (done) toast(done); },
    onError: (e: Error) => toast(e.message, { bad: true }),
  });
  return { busy: run.isPending, doing: run.isPending ? run.variables.id : undefined, run: (work: () => Promise<unknown>, done?: string, id?: string) => run.mutate({ work, done, id }) };
}
