// solve finds a string whose hash, with the challenge, starts with enough zero
// bits. It costs a person nothing and a thousand bots a thousand times as much.
export async function solve(text: string, bits: number): Promise<string> {
  const encode = new TextEncoder();
  for (let n = 0; ; n++) {
    const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", encode.encode(`${text}:${n}`)));
    let zeros = 0;
    for (const byte of hash) {
      zeros += byte ? Math.clz32(byte) - 24 : 8;
      if (byte) break;
    }
    if (zeros >= bits) return String(n);
  }
}
