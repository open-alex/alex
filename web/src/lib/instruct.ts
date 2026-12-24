import { answered } from "@/api/webAccess";
import { drop, useSent, useTextDraft, writeSent, type Sent } from "./composer";

/**
 * 对一件事说的话。写的字一直在对话框里，这里另记交出去了、还没等到回音的那句，刷新也在。
 * 编号是本人看着的那一版，那一版只收一句，所以再交一次不会说两遍。
 */
export function useInstruct(mission: string) {
  const id = "mission:" + mission;
  const [words, setWords] = useTextDraft(id);
  const { all: lost } = useSent(id);
  return {
    words,
    setWords,
    lost,
    /** 交出去，回话说没办就当没有过这一次。 */
    say: async <T,>(number: string, post: () => Promise<T>) => {
      writeSent(id, [{ text: words, files: [], number, at: "unheard" }]);
      try {
        const res = await post();
        writeSent(id, []);
        setWords("");
        return res;
      } catch (e) {
        if (answered(e)) writeSent(id, lost);
        throw e;
      }
    },
    /** 知道交到了，或者本人不要了。对话框里还是这一句的，一起收掉。 */
    settle: (it: Sent) => {
      drop(it.number);
      setWords((now) => (now === it.text ? "" : now));
    },
    /** 看过了新的一版，对话里没有这一句，就是没交到。再交是对新的一版说的。 */
    forget: () => writeSent(id, []),
  };
}
