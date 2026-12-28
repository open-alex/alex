import { test, expect } from "./fixture.js";

// The reading column is the available space, regardless of which sidebars
// are open. Measure the actual card, not its already full-width parent.
export async function checkCardWidth(card, name) {
  await expect(card).toBeVisible();
  const frames = await card.evaluate(async element => {
    const column = element.closest(".companion-stream-inner");
    const edges = node => {
      const { left, right } = node.getBoundingClientRect();
      return [left, right];
    };
    const result = [];
    for (let i = 0; i < 3; i++) {
      await new Promise(requestAnimationFrame);
      result.push({
        column: edges(column),
        card: edges(element),
        overflow: element.scrollWidth - element.clientWidth,
      });
    }
    return result;
  });
  await test.info().attach(name + "-width.json", { contentType: "application/json", body: JSON.stringify(frames) });
  const gaps = frames.flatMap(({ card, column }) => card.map((x, i) => Math.abs(x - column[i])));
  expect(Math.max(...gaps), name + " 左右两边与正文对齐").toBeLessThanOrEqual(1);
  expect(Math.max(...frames.map(f => f.overflow)), name + " 没有横向溢出").toBeLessThanOrEqual(1);
}
