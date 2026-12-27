/**
 * claude 的替身怎么答一次性的小问题，是它自己源码里的一段。
 * 提交前问要不要先留着：最后一句是 wait 才留。留着以后问他放行没有：最后一句不是 wait 就是放行了。
 * 前面断掉的一句有没有让接着做：最后一句说了「接着」才算。
 * 问提交说明就回这一行；起对话标题时回 title，空着就是起不出来。
 * wait 和 title 是替身源码里的式子，读得到它自己的变量。
 */
export const commitLine = "写对最后的得数";
export const small = (wait = "undefined", title = '""') => `
if(process.argv.includes("--no-session-persistence")) {
  const asked=require("node:fs").readFileSync(0,"utf8"),said=[...asked.matchAll(/"user": (".*")/g)].map(m=>JSON.parse(m[1])).at(-1);
  const answers=asked.includes('"state_of_the_change"')?["not_yet","approved"]:["wait","commit"];
  const result=asked.includes('"unfinished_requests"')?{choice:said.includes("接着")?"goes_on":"not_said",sure:0.95}
    :asked.includes('"messages_in_order"')?{choice:answers[said===${wait}?0:1],sure:0.95}:{title:asked.includes("提交说明")?${JSON.stringify(commitLine)}:${title}};
  console.log(JSON.stringify({type:"result",result:JSON.stringify(result)}));process.exit(0);
}`;
