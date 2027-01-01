import RequiredFlows from "./required.js";

// For `playwright test --list`: counts the cases of files that run later, or elsewhere. Only a short
// list leaves a receipt, the same one as a run that stops before its first case.
export default class Listed extends RequiredFlows {
  constructor() {
    super({ results: process.env.UX_RESULTS, strict: true, selected: process.env.ALEX_UX_FILES.split(" "), early: true, stop: () => {} });
  }

  onEnd() {
    if (this.stopped) return { status: "failed" };
  }
}
