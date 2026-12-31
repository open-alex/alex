import { expect } from "./fixture.js";

export async function useEnglish(request) {
  const config = await (await request.get("/api/v1/config")).json();
  const saved = await request.patch("/api/v1/config", { data: { ...config, language: "en" } });
  expect(saved.ok(), await saved.text()).toBeTruthy();
}
