/**
 * 经过 Alex 服务器的那一段是锁着的：钥匙这一次连接现做，只在网页和设备两头。
 * 另一头是 internal/desktop/seal.go，两边要一起改。
 */
export interface Lock { shut: (what: Uint8Array<ArrayBuffer>) => Promise<Uint8Array<ArrayBuffer>>; open: (raw: ArrayBuffer) => Promise<ArrayBuffer> }

const P256 = { name: "ECDH", namedCurve: "P-256" } as const, NUMBER = 8;
const words = (it: string) => new TextEncoder().encode(it);
const nonce = (number: Uint8Array) => {
  const out = new Uint8Array(12);
  out.set(number, 4);
  return out;
};
export const inText = (raw: Uint8Array) => btoa(String.fromCharCode(...raw));
const fromText = (said: string) => Uint8Array.from(atob(said), (c) => c.charCodeAt(0));

/** 先把自己这半边给出去，拿到那边的半边以后才有锁。 */
export async function halfOf() {
  const mine = await crypto.subtle.generateKey(P256, false, ["deriveBits"]);
  const near = new Uint8Array(await crypto.subtle.exportKey("raw", mine.publicKey));
  const meet = async (said: string): Promise<Lock> => {
    const theirs = fromText(said), far = await crypto.subtle.importKey("raw", theirs, P256, false, []);
    const shared = await crypto.subtle.importKey("raw", await crypto.subtle.deriveBits({ name: "ECDH", public: far }, mine.privateKey, 256), "HKDF", false, ["deriveKey"]);
    const salt = new Uint8Array([...near, ...theirs]);
    const key = (way: string, use: KeyUsage) => crypto.subtle.deriveKey({ name: "HKDF", hash: "SHA-256", salt, info: words("alex desktop " + way) }, shared, { name: "AES-GCM", length: 256 }, false, [use]);
    const [out, back] = await Promise.all([key("to the device", "encrypt"), key("to the page", "decrypt")]);
    let n = 0, heard = 0;
    return {
      shut: async (what) => {
        const number = new Uint8Array(NUMBER);
        new DataView(number.buffer).setBigUint64(0, BigInt(++n));
        const sealed = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce(number) }, out, what)), all = new Uint8Array(NUMBER + sealed.length);
        all.set(number);
        all.set(sealed, NUMBER);
        return all;
      },
      open: async (raw) => {
        const number = Number(new DataView(raw).getBigUint64(0));
        if (number <= heard) throw new Error("heard before");
        const what = await crypto.subtle.decrypt({ name: "AES-GCM", iv: nonce(new Uint8Array(raw, 0, NUMBER)) }, back, new Uint8Array(raw, NUMBER));
        heard = number;
        return what;
      },
    };
  };
  return { near: inText(near), meet };
}
