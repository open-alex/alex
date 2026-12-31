/** 每个词都要出现，在哪一段、什么顺序都行。只记得几个词的人不必写出原句。 */
export function matches(query: string, texts: string[]) {
  const all = texts.join("\n").toLowerCase();
  return query.toLowerCase().split(/\s+/).every((word) => all.includes(word));
}
