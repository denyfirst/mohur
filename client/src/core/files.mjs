// File names come from the sender's computer, and a partner's sender is not
// ours to trust. A name is shown and offered for saving only as plain
// visible characters: no control characters, and none of the invisible
// direction marks that can make "invoice[RLO]fdp.exe" read as
// "invoiceexe.pdf".

// Control characters, direction marks and other invisible formatting, as
// code point ranges, so this file holds none of them itself.
export const HIDDEN_RANGES = [[0x00, 0x1f], [0x7f, 0x9f], [0xad, 0xad], [0x61c, 0x61c], [0x180e, 0x180e], [0x200b, 0x200f],
  [0x202a, 0x202e], [0x2060, 0x206f], [0xfeff, 0xfeff], [0xfff9, 0xfffb]];
export const hidden = (cp) => HIDDEN_RANGES.some(([a, b]) => cp >= a && cp <= b);

// Characters Windows does not allow in a file name, by code: < > : " / \ | ? *
const RESERVED = new Set([0x3c, 0x3e, 0x3a, 0x22, 0x2f, 0x5c, 0x7c, 0x3f, 0x2a]);

// Names Windows keeps for devices, with or without an extension. It takes
// the superscript digits one, two and three for COM and LPT too.
const DIGITS = ['0', '1', '2', '3', '4', '5', '6', '7', '8', '9', ...[0xb9, 0xb2, 0xb3].map((c) => String.fromCodePoint(c))];
const DEVICES = new Set(['con', 'prn', 'aux', 'nul', ...DIGITS.flatMap((d) => ['com' + d, 'lpt' + d])]);

export const MAX_NAME = 255;

// cleanFileName returns the name as it is shown and saved.
export function cleanFileName(name) {
  const kept = [];
  for (const ch of String(name ?? '')) {
    const cp = ch.codePointAt(0);
    if (hidden(cp)) continue;
    kept.push(RESERVED.has(cp) ? '_' : ch);
  }
  let s = kept.join('').trim();
  // A long name is cut in the middle of its base, so it keeps its extension.
  if (Array.from(s).length > MAX_NAME) {
    const dot = s.lastIndexOf('.');
    const ext = dot > 0 && s.length - dot <= 16 ? s.slice(dot) : '';
    s = Array.from(s.slice(0, s.length - ext.length)).slice(0, MAX_NAME - Array.from(ext).length).join('').trimEnd() + ext;
  }
  // Windows drops trailing dots and spaces, which would change the extension.
  while (s.endsWith('.') || s.endsWith(' ')) s = s.slice(0, -1);
  if (!s) return 'file';
  if (DEVICES.has(s.split('.')[0].trimEnd().toLowerCase())) s = '_' + s;
  return s;
}
