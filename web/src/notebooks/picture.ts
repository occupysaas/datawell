// How large a picture is, from its first bytes. A small file can become a huge picture,
// so this is known before the browser opens it. Saved output never went through the server's check.
const mostBytes = 5 << 20
const mostPoints = 20_000_000

export function pictureSize(bytes: Uint8Array): { type: string; width: number; height: number } | undefined {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  if (bytes.length >= 24 && view.getUint32(0) === 0x89504e47 && view.getUint32(4) === 0x0d0a1a0a && view.getUint32(12) === 0x49484452)
    return { type: 'image/png', width: view.getUint32(16), height: view.getUint32(20) }
  if (bytes.length < 4 || view.getUint16(0) !== 0xffd8) return
  let at = 2
  while (at + 9 <= bytes.length) {
    if (bytes[at] !== 0xff) return
    const marker = bytes[at + 1]!
    if (marker === 0xff) { // padding
      at++
      continue
    }
    // The frame header. C4, C8 and CC are other things.
    if (marker >= 0xc0 && marker <= 0xcf && ![0xc4, 0xc8, 0xcc].includes(marker))
      return { type: 'image/jpeg', width: view.getUint16(at + 7), height: view.getUint16(at + 5) }
    if (marker === 0xd9 || marker === 0xda) return
    at += marker === 0x01 || (marker >= 0xd0 && marker <= 0xd7) ? 2 : 2 + view.getUint16(at + 2)
  }
}

/** The bytes of a picture that is safe to open, or nothing. */
export function pictureBytes(data: string, type: string) {
  if (data.length > mostBytes * 1.4) return
  const bytes = Uint8Array.from(atob(data), (c) => c.charCodeAt(0))
  const size = pictureSize(bytes)
  if (size?.type === type && bytes.length <= mostBytes && size.width > 0 && size.height > 0 && size.width * size.height <= mostPoints) return bytes
}
