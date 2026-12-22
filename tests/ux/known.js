import { test } from "@playwright/test";

// Keep the assertion for a problem that package `pkg` has yet to fix. Today it
// must fail, which lists it; once it passes, the leftover marker turns the
// case red. Read the values first and only compare them in here: a page
// assertion fails the same way when the page is gone, the API is down or the
// element never existed, so forgiving one would hide a broken environment.
export async function knownGap(pkg, compare) {
  let late;
  try {
    late = compare();
  } catch (error) {
    if (!error.matcherResult) throw error;
    test.info().annotations.push({ type: "known", description: pkg });
    return;
  }
  if (late) throw new Error("knownGap 里只放同步比较，要比较的值先在外面取好", { cause: await late.catch((e) => e) });
  throw new Error(pkg + " 已修好，删掉这条用例里的 knownGap 标记");
}
