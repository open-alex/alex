import { test } from "@playwright/test";

// Keep the assertion for a problem that package `pkg` has yet to fix. Today it
// must fail, which lists it; once it passes, the leftover marker turns the
// case red. Only a failed expect() counts: a dead Hub or a broken script still
// fails the case, which test.fail() would swallow.
export async function knownGap(pkg, assertion) {
  try {
    await assertion();
  } catch (error) {
    if (!error.matcherResult) throw error;
    test.info().annotations.push({ type: "known", description: pkg });
    return;
  }
  throw new Error(pkg + " 已修好，删掉这条用例里的 knownGap 标记");
}
