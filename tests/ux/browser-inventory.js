import { writeFileSync } from "node:fs";
import { basename } from "node:path";

// Playwright's JSON listing combines the projects of one spec under its
// first ID. Keep the actual test ID for every project, as required.js does.
export default class BrowserInventory {
  onBegin(_, suite) {
    const rows = suite.allTests().map(test => {
      const project = test.parent.project().name;
      return [test.id, (project === "本机" ? "" : project + " ") + basename(test.location.file)];
    });
    writeFileSync(process.env.ALEX_CASE_MANIFEST, JSON.stringify(rows), { flag: "wx" });
  }
}
