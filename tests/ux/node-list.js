import { expect } from "./fixture.js";

const phone = (page) => page.viewportSize().width < 768;

// A row opens its device: beside the list on a desktop, in place of it on a phone.
export async function inspectDevice(page, name) {
  await page.locator("[data-node-row], [data-inspecting]").first().waitFor();
  await closeDeviceSheet(page);
  const row = page.locator(`[data-node-row="${name}"]`);
  await row.click();
  const panel = page.locator("[data-inspecting]");
  await expect(panel.getByRole("heading", { name, exact: true })).toBeVisible();
  await expect(page).toHaveURL(new RegExp("/nodes/" + (await panel.getAttribute("data-inspecting")) + "$"));
  return panel;
}

export async function closeDeviceSheet(page) {
  if (!phone(page) || !await page.locator("[data-inspecting]").count()) return;
  await page.locator("main").getByRole("button", { name: "设备", exact: true }).click();
  await expect(page.locator("[data-inspecting]")).toHaveCount(0);
}

/** What only the menu of a device offers. */
export async function deviceMenu(page, device, name) {
  await page.getByRole("button", { name: device + "，更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

/** 打开清单里的一个仓库，返回它的详情。 */
export async function inspectRepository(page, row) {
  const id = await row.getAttribute("data-repository-row");
  await row.click();
  const detail = page.locator("[data-repository]");
  await expect(detail).toHaveAttribute("data-repository", id);
  await expect(page).toHaveURL(/[?&]repo=/);
  return detail;
}

export async function leaveRepository(page) {
  if (phone(page)) await page.locator("main").getByRole("button", { name: "仓库", exact: true }).click();
}

/** 仓库详情里，一个在用它的项目能做的。 */
export async function repositoryMenu(page, project, name) {
  await page.locator(`[data-used-by="${project}"]`).getByRole("button", { name: project + "，更多操作", exact: true }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

/** 一台假设备连上 Alex，报自己的版本和标签。返回的那个用来断开。 */
export async function attach(site, device, program, onPart) {
  const conn = new WebSocket(site.hub.replace(/^http/, "ws") + "/ws/node", {
    headers: { Authorization: "Bearer " + device.token, "X-Alex-Node-ID": device.node.ID, "X-Alex-Node-Name": device.node.Name },
  });
  const send = (msg) => conn.send(JSON.stringify({jsonrpc: "2.0", ...msg}));
  await new Promise((resolve, reject) => {
    conn.onerror = () => reject(new Error("test node did not connect"));
    conn.onopen = () => send({ id: "register", method: "node.register", params: {
      protocol_version: 1, node_name: device.node.Name, labels: {}, harnesses: [], last_node_event_seq: 0, ...program,
    }});
    conn.onmessage = async ({data}) => {
      const msg = JSON.parse(data);
      if (msg.id === "register") return msg.error ? reject(new Error("registration refused")) : resolve();
      if (msg.method === "hub.update_program") {
        const refused = await onPart(msg.params);
        if (conn.readyState === WebSocket.OPEN) send({id:msg.id,...(refused?.code ? {error:refused} : {result:{ok:true}})});
      }
    };
  });
  return Object.assign(() => conn.close(), { /** 设备说自己手上在做什么 */ tell: (activities) => send({ method: "node.activity", params: { activities } }) });
}
