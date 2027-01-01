/**
 * Counts what React draws again, in the build that ships. It listens where the
 * React developer tools do, so the page itself carries nothing for the test.
 * `lines` is by the row (data-line) a component stands in, "" outside of one,
 * and "steps" for what is listed as done in it.
 */
export const countDraws = (page) => page.addInitScript(() => {
  const count = (window.draws = { all: 0, lines: {}, commits: 0, names: {} });
  const drawn = new Set([0, 1, 11, 14, 15]); // functions, classes, forwardRef and memo
  const walk = (fiber, line) => {
    if (fiber.tag === 5) line = fiber.memoizedProps["data-line"] ?? ("data-steps" in fiber.memoizedProps ? "steps" : line);
    const was = fiber.alternate;
    if (drawn.has(fiber.tag) && (!was || fiber.flags & 1)) {
      count.all++;
      count.lines[line] = (count.lines[line] ?? 0) + 1;
      const name = (fiber.type?.type ?? fiber.type?.render ?? fiber.type)?.name || "?";
      count.names[name] = (count.names[name] ?? 0) + 1;
    }
    if (was && was.child === fiber.child) return; // nothing below was touched
    const before = new Set();
    for (let it = was?.child; it; it = it.sibling) before.add(it);
    for (let it = fiber.child; it; it = it.sibling) if (!before.has(it)) walk(it, line);
  };
  window.__REACT_DEVTOOLS_GLOBAL_HOOK__ = {
    supportsFiber: true, renderers: new Map(), inject: () => 1, checkDCE() {}, onCommitFiberUnmount() {}, onPostCommitFiberRoot() {},
    onCommitFiberRoot(_, root) { count.commits++; walk(root.current, ""); },
  };
});
/** From here on. */
export const clearDraws = (page) => page.evaluate(() => Object.assign(window.draws, { all: 0, lines: {}, commits: 0, names: {} }));
export const draws = (page) => page.evaluate(() => window.draws);
