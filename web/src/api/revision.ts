/** 打开以来读到的里面最旧的一份，是 Hub 变到哪里时开始读的。 */
let oldest = Infinity;
let wanted = 0;
let older = () => {};

/** 每份回答都写着开始读的时候 Hub 变到了哪里。没写的当作最旧。 */
export function noteRevision(answer: Response) {
  oldest = Math.min(oldest, Number(answer.headers.get("X-Alex-Revision")));
  if (oldest >= wanted) return;
  wanted = 0;
  older();
}

/** 打开以来读的有早于 revision 的，就叫一声。还在路上的，到了才知道。 */
export function ifOlder(revision: number, tell: () => void) {
  wanted = revision;
  older = tell;
  if (oldest >= wanted) return;
  wanted = 0;
  tell();
}
