// Match whole top-level rules, including their selectors and any surrounding at-rule.
// The sheets come in different orders. Only a common subsequence can be shared
// without moving a rule past another one in either cascade.
export function responsive(desktop, mobile) {
  const lengths = Array.from({ length: desktop.length + 1 }, () => new Uint32Array(mobile.length + 1));
  for (let i = desktop.length - 1; i >= 0; i--) {
    for (let j = mobile.length - 1; j >= 0; j--) {
      lengths[i][j] = desktop[i] === mobile[j]
        ? 1 + lengths[i + 1][j + 1]
        : Math.max(lengths[i + 1][j], lengths[i][j + 1]);
    }
  }

  const wide = "(min-width: 768px)", phone = "(max-width: 767.98px)";
  // Keep even the fractional gap between the two media queries.
  const both = wide + ", " + phone;
  const lines = [];
  let current;
  function emit(media, rule) {
    if (current !== media) {
      if (current) lines.push("}");
      lines.push(`@media ${media} {`);
      current = media;
    }
    lines.push(rule);
  }
  let i = 0, j = 0;
  while (i < desktop.length || j < mobile.length) {
    if (desktop[i] === mobile[j]) {
      emit(both, desktop[i++]);
      j++;
    } else if (j === mobile.length || (i < desktop.length && lengths[i + 1][j] >= lengths[i][j + 1])) {
      emit(wide, desktop[i++]);
    } else {
      emit(phone, mobile[j++]);
    }
  }
  if (current) lines.push("}");
  return lines.join("\n");
}
