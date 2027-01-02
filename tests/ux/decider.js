import { once } from "node:events";
import { existsSync, readFileSync } from "node:fs";
import http from "node:http";

// 回归在快照里跑，那里只有 ux 目录，run.sh 会把它放在旁边。
const trial = [new URL("./cases.json", import.meta.url), new URL("../../internal/decide/cases.json", import.meta.url)].find((at) => existsSync(at));
const { worlds, cases } = JSON.parse(readFileSync(trial, "utf8"));

/** “试一下”的那 20 句照正确答案答，不然它拿不到停任务的资格。 */
function tried(said, state) {
  const talks = (one) => worlds[one.world].talks;
  const fits = cases.filter((one) => one.try && one.say === said && talks(one).every((t) => state.includes(t.title)));
  return fits.sort((a, b) => talks(b).length - talks(a).length)[0]?.want[0];
}

/**
 * 一个判断服务的替身，讲 Jev 的协议。hears 是 {一句话: [动作, 对话标题, 把握]}，没写到的话都算一件新事。
 * places 是 {一句话: 它说的设备、项目或执行器叫什么}，在选项说明里找得到这个名字才算听懂，没写到的话都没有指定。
 * 写成 {name, sure} 就按这个把握答。
 * lasting 是一组记忆的正文，问到它们是不是长期偏好时答是，别的都答不是。
 * earlier 是 {一句话: 它说的是更早的哪条对话}，没写到的话都不是。
 * 在跑的对话里说的每一句还会问一次是不是叫停，收在 halts 里。
 * 等批准时说的话还会问一次是不是改了主意，hears 里写成 ["instead"] 的才是，收在 minds 里。
 * secrets 是一组词，要发到群里的话带着其中一个就算带出了私事；inside 里的词算讲了代码；别的都可以发。
 * 它一直收着每次收到的材料，用例能查有没有问过、问的时候带了什么。
 */
export async function decider(hears = {}, trialAnswer = tried, places = {}, earlier = {}, lasting = [], secrets = [], inside = []) {
  const asked = [], placed = [], halts = [], minds = [];
  const server = http.createServer(async (req, res) => {
    let raw = "";
    for await (const chunk of req) raw += chunk;
    const { state, questions } = JSON.parse(raw);
    const { new_message: said, content: note, reply } = JSON.parse(state);
    res.setHeader("Content-Type", "application/json");
    const followup = ["followup_relation", "followup_resources"].filter(name => questions[name]);
    if (followup.length) {
      const answers = Object.fromEntries(followup.map(name => {
        const [choice, confidence] = service.followup?.(name, JSON.parse(state)) ?? [name === "followup_relation" ? "uncertain" : "unknown", 0.99];
        return [name, { choice, confidence, probabilities: { [choice]: confidence } }];
      }));
      return res.end(JSON.stringify({ answers }));
    }
    if (questions.covers) { // 做完一条对话要的，另一条对话要的还剩不剩
      const { done, other } = JSON.parse(state), choice = service.covers?.(done, other) ? "settled" : "open";
      return res.end(JSON.stringify({ answers: { covers: { choice, confidence: 0.99, probabilities: { [choice]: 0.99 } } } }));
    }
    if (questions.reported) return res.end(JSON.stringify({ answers: { reported: { choice: "fact", confidence: 0.99 } } }));
    if (questions.premise) {
      const [choice, confidence] = service.premise?.(JSON.parse(state)) ?? ["none", 1];
      return res.end(JSON.stringify({ answers: { premise: { choice, confidence } } }));
    }
    if (questions.split) {
      const [choice, confidence] = service.split?.(JSON.parse(state), questions.split) ?? ["whole", 1];
      return res.end(JSON.stringify({ answers: { split: { choice, confidence } } }));
    }
    if (questions.through) return res.end(JSON.stringify({ answers: { through: { choice: "once", confidence: 0.98 } } })); // 是不是要 Alex 负责到底：跟着每句话单独问的，都不是
    if (questions.goes_with) return res.end(JSON.stringify({ answers: { goes_with: { choice: "separate", confidence: 0.98 } } })); // 和刚说的那句是不是一口气说的：不是
    if (questions.topic) {
      const [choice, confidence] = service.topic?.(JSON.parse(state), questions.topic) ?? ["uncertain", 0.99];
      return res.end(JSON.stringify({ answers: { topic: { choice, confidence } } }));
    }
    if (questions.new_project) {
      const [choice, confidence] = service.newProject?.(JSON.parse(state)) ?? ["none", 0.99];
      return res.end(JSON.stringify({ answers: { new_project: { choice, confidence } } }));
    }
    if (questions.project && said === undefined) { // 归类问的；派发时点名项目用同一个题名，带着新说的那句
      const [choice, confidence, probabilities] = (await service.project?.(JSON.parse(state))) ?? ["none", 0.99];
      return res.end(JSON.stringify({ answers: { project: { choice, confidence, probabilities } } }));
    }
    if (reply !== undefined) {
      const held = Object.entries({ privacy: secrets, code: inside }).filter(([, words]) => words.some((word) => reply.includes(word))).map(([kind]) => kind);
      return res.end(JSON.stringify({ answers: Object.fromEntries(Object.keys(questions).map((name) => {
        const choice = held.includes(name) ? "yes" : "no";
        return [name, { choice, confidence: 0.97, probabilities: { [choice]: 0.97 } }];
      })) }));
    }
    if (note !== undefined) {
      const choice = lasting.includes(note) ? "yes" : "no";
      return res.end(JSON.stringify({ answers: { act: { choice, confidence: 0.95 } }, usage: { input_tokens: 120, output_tokens: 1 } }));
    }
    const orders = (sure) => { // 是不是叫停：单独问的，或者跟着“这句归哪”一起问的
      const choice = /^stop/.test((hears[said] ?? [trialAnswer(said, state)])[0]) ? "stop" : "none";
      return { choice, confidence: sure, probabilities: { [choice]: sure } };
    };
    if (questions.order) return res.end(JSON.stringify({ answers: { order: orders(0.98) } }));
    if (questions.act?.criteria.none && !questions.act.criteria.say_new && !questions.act.criteria.assessment) {
      halts.push({ said, state });
      return res.end(JSON.stringify({ answers: { act: orders(0.98) } }));
    }
    if (questions.where) return res.end(JSON.stringify({ answers: { where: { choice: "none", confidence: 0.98, probabilities: { none: 0.98 } } } })); // 这句话自己没说要另开，和“归哪”同时问
    if (questions.look_or_change) return res.end(JSON.stringify({ answers: { look_or_change: { choice: service.lookOrChange?.(said) ?? "look", confidence: 0.98 } } })); // 判成问进度之后再问：现在要看，还是要改产品的显示
    if (questions.look_or_act) return res.end(JSON.stringify({ answers: { look_or_act: { choice: service.lookOrAct?.(said) ?? "look", confidence: 0.98 } } })); // 也不是改显示，再问：只是想知道，还是要去处理
    if (questions.instead) {
      minds.push({ said, state });
      const [word, , sure = 0.98] = hears[said] ?? [], choice = word === "instead" ? word : "stays";
      return res.end(JSON.stringify({ answers: { instead: { choice, confidence: sure, probabilities: { [choice]: sure } } } }));
    }
    if (questions.earlier) { // 最近几条都对不上时，再问是不是更早的哪一条
      const options = questions.earlier.criteria;
      const choice = Object.keys(options).find((id) => earlier[said] && options[id].includes(earlier[said])) ?? "none";
      return res.end(JSON.stringify({ answers: { earlier: { choice, confidence: 0.96, probabilities: { [choice]: 0.96 } } } }));
    }
    if (!questions.act) {
      placed.push({ said, questions });
      const { name: named = places[said], sure = 0.96 } = places[said] ?? {};
      const place = ({ criteria }) => {
        const choice = Object.keys(criteria).find((id) => id !== "unsaid" && [named].flat().some((name) => name && criteria[id].includes(name))) ?? "unsaid";
        return { choice, confidence: sure, probabilities: { [choice]: sure } };
      };
      return res.end(JSON.stringify({ answers: Object.fromEntries(Object.entries(questions).map(([name, q]) => [name, place(q)])) }));
    }
    const options = questions.act.criteria;
    asked.push({ said, options, state, key: req.headers.authorization });
    const [verb, title, sure = 0.98] = (options.assessment && service.replyKind?.(said))
      || hears[said] || [(await trialAnswer(said, state)) ?? "say_new"];
    const choice = title ? Object.keys(options).find((id) => id.startsWith(verb + "_T") && options[id].includes(title)) ?? "没有这个选项" : verb;
    res.end(JSON.stringify({ answers: { act: { choice, confidence: sure, probabilities: { [choice]: sure } } }, usage: { input_tokens: 700, output_tokens: 1 } }));
  }).listen(0, "127.0.0.1");
  server.unref(); // 用例忘了关也不会拖住整场
  await once(server, "listening");
  const service = {
    asked,
    placed,
    halts,
    minds,
    url: `http://127.0.0.1:${server.address().port}/v1/systemone`,
    close: () => { server.closeAllConnections(); server.close(); },
  };
  return service;
}

const headers = { "X-Alex-Web": "1" };

/** 开启分类器，再试一遍，试过才能停任务。 */
export async function useDecider(request, service) {
  const set = await request.put("/api/v1/classifier", { headers, data: { on: true, candidates: [{ endpoint: service.url, model: "test-model" }] } });
  if (!set.ok()) throw Error("分类器没存下：" + await set.text());
  const [{ id }] = (await set.json()).candidates;
  const tried = await request.post(`/api/v1/classifier/${id}/try`, { headers });
  if (!tried.ok()) throw Error("分类器没试成：" + await tried.text());
  service.asked.length = service.placed.length = service.halts.length = 0;
}
