import { test, expect, capture, visit, settingsSection } from "./fixture.js";
import { pair, connect } from "./device.js";

test.use({ entry:"domain", here:false });
for(const width of [390,1440]) {
 test("助理身份单独预览和发布，重启后传到执行器，个人指令仍独立 " + width, async ({ page, request, site })=>{
  await page.setViewportSize({width,height:900});
  const label="Alex 的身份", marker="你是审阅伙伴，发现错误请指出证据。";
  const current=()=>page.locator("[data-identity]");
  const button=(el,name)=>el.getByRole("button",{name,exact:true});
  await page.goto("/");
  await visit(page,"设置");
  await settingsSection(page,"instructions","全局指令");
  await page.getByText(label,{exact:true}).first().click();
  const identity=current();
  await expect(identity.getByLabel("助理身份说明")).toBeVisible({timeout:4000});
  await identity.getByLabel("助理身份说明").fill(marker);
  await button(identity,"预览变更").click();
  const dialog=page.getByRole("dialog");
  await expect(dialog).toContainText(marker);
  const get=async(scope="")=>(await (await request.get("/api/v1/settings/instructions"+scope)).json()).versions;
  expect(await get("?scope=assistant")).toHaveLength(0);
  await button(dialog,"发布新版本").click();
  await expect.poll(async()=> (await get("?scope=assistant"))[0]?.markdown).toBe(marker);
  await expect(dialog).toHaveCount(0);
  expect(await get()).toHaveLength(0);
  await site.restart();
  await page.reload();
  await page.getByText(label,{exact:true}).first().click();
  await expect(identity.getByLabel("助理身份说明")).toHaveValue(marker);
  await capture(page,"identity");
  const d=await connect(site.hub,"laptop",await pair(request,"laptop"));
  try{
    const res=await request.post("/api/v1/chat/send",{data:{prompt:"帮我核对明细",harness:"fake"}});
    expect(res.ok()).toBe(true);
    const command=await d.turn();
    expect(command.prefix_block).toContain(marker);
    expect(command.ledger_block??"").not.toContain(marker);
    d.report(command,"assistant.message",{text:"给我一份明细。"});
    d.report(command,"session.completed",{});
  }finally{d.leave()}
 });
}
