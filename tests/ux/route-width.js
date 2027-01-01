import { writeFile } from "node:fs/promises";
import { test, expect, capture, settledPanel } from "./fixture.js";

// The question stands in the reading column as wide as the composer, and its
// words, its choices and its buttons start on one line.
export async function checkRouteWidth(page, ask, name, settledImage = name + "-settled") {
  const dock = page.locator("main .companion-composer-dock");
  await expect(ask).toBeVisible();
  await expect(page.locator("main .companion-stream-inner")).not.toContainText(/\[fake turn|cwd=|\[FAKE:/i);
  await capture(page, name + "-opening");
  // On phones the input loses focus before the tabs finish sliding back.
  if (page.viewportSize().width < 768) {
    await expect(page.locator('main .look[data-kb-open="true"]')).toHaveCount(0);
    await settledPanel(page.locator(".mob-bnav-wrap"));
  }
  await settledPanel(dock);
  await settledPanel(ask);
  const frames = await ask.evaluate(async (el) => {
    const frames = [];
    for (let i = 0; i < 3; i++) {
      await new Promise(requestAnimationFrame);
      const edges = (node) => {
        const b = node.getBoundingClientRect();
        return [b.left, b.right];
      };
      const title = el.querySelector("[data-slot=card-title]"), note = el.querySelector("[data-slot=card-description]");
      const words = [...el.querySelectorAll("[data-slot=item-title]")], controls = [...el.querySelectorAll("button")];
      frames.push({
        column: edges(el.closest(".companion-stream-inner")), composer: edges(document.querySelector("main .composer")),
        card: edges(el), starts: [title, note, ...words].map((node) => edges(node)[0]),
        align: getComputedStyle(title).textAlign,
        overflow: Math.max(document.documentElement.scrollWidth - innerWidth, el.scrollWidth - el.clientWidth),
        missed: controls.filter((node) => {
          const b = node.getBoundingClientRect();
          return !node.contains(document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2));
        }).map((node) => node.getAttribute("aria-label") || node.textContent),
      });
    }
    return frames;
  });
  const path = test.info().outputPath(name + ".json");
  await writeFile(path, JSON.stringify(frames, null, 2));
  await test.info().attach(name + "-geometry", { path, contentType: "application/json" });
  await capture(page, settledImage);
  const end = frames.at(-1);
  const gap = (a, b) => Math.max(...a.map((v, i) => Math.abs(v - b[i])));
  expect.soft(gap(end.card, end.column), name + " 与阅读栏对齐").toBeLessThanOrEqual(1);
  expect.soft(frames.every((f) => gap(f.card, end.card) < 1), name + " 已停稳").toBe(true);
  // The phone uses 16px reading margins and a 12px composer inset.
  expect.soft(gap(end.card, end.composer), name + " 与输入框两侧对齐").toBeLessThanOrEqual(page.viewportSize().width < 768 ? 4 : 1);
  expect.soft(Math.abs(end.card[0] + end.card[1] - end.composer[0] - end.composer[1]), name + " 与输入框同中心").toBeLessThanOrEqual(2);
  expect.soft(["start", "left"]).toContain(end.align);
  expect.soft(Math.max(...end.starts) - Math.min(...end.starts), name + " 字从同一条线起").toBeLessThanOrEqual(1);
  expect.soft(end.overflow).toBeLessThanOrEqual(0);
  expect.soft(end.missed, name + " 按钮和选择框按得到").toEqual([]);
}
