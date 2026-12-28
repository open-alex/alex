import { writeFile } from "node:fs/promises";
import { test, expect, capture, settledPanel } from "./fixture.js";

// The question, the owner's quotation and the action row belong to the
// same reading column. A wide outer row can still contain a narrow bubble.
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
      const bubble = el.querySelector("[data-intent=question]"), text = bubble.querySelector(".md p");
      const quote = el.querySelector(".hm-over"), actions = el.querySelector(".companion-choice-row");
      const controls = [...el.querySelectorAll("button, select")];
      frames.push({
        column: edges(el.closest(".companion-stream-inner")), composer: edges(document.querySelector("main .composer")),
        bubble: edges(bubble), quote: edges(quote), actions: edges(actions),
        starts: [edges(quote.querySelector("svg"))[0], edges(actions.querySelector("button"))[0]],
        align: getComputedStyle(text).textAlign,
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
  for (const key of ["bubble", "quote", "actions"]) {
    expect.soft(gap(end[key], end.column), name + " " + key + " 与阅读栏对齐").toBeLessThanOrEqual(1);
    expect.soft(frames.every((f) => gap(f[key], end[key]) < 1), name + " " + key + " 已停稳").toBe(true);
  }
  // The phone uses 16px reading margins and a 12px composer inset.
  expect.soft(gap(end.bubble, end.composer), name + " 与输入框两侧对齐").toBeLessThanOrEqual(page.viewportSize().width < 768 ? 4 : 1);
  expect.soft(Math.abs(end.bubble[0] + end.bubble[1] - end.composer[0] - end.composer[1]), name + " 与输入框同中心").toBeLessThanOrEqual(2);
  expect.soft(["start", "left"]).toContain(end.align);
  expect.soft(end.starts.map((x) => Math.round(x))).toEqual([Math.round(end.column[0]), Math.round(end.column[0])]);
  expect.soft(end.overflow).toBeLessThanOrEqual(0);
  expect.soft(end.missed, name + " 按钮和选择框按得到").toEqual([]);
}
