// File names come from the sender's computer, and a partner's sender is not
// ours to trust. A name is shown and offered for saving only as plain
// visible characters: no control characters, none of the invisible direction
// marks that can make "invoice[RLO]fdp.exe" read as "invoiceexe.pdf", and no
// run of blank ones that pushes the ".exe" of "invoice.pdf      .exe" out of
// sight.

// Control characters, invisible formatting such as direction marks, halves
// of a character, and what fonts draw as nothing: the fillers Unicode calls
// ignorable, the empty braille pattern, the object mark and the null
// notehead.
const HIDDEN = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\u{2800}\u{fffc}\u{1d159}]/u;
export const hidden = (ch) => HIDDEN.test(ch);

// Characters Windows does not allow in a file name, by code: < > : " / \ | ? *
const RESERVED = new Set([0x3c, 0x3e, 0x3a, 0x22, 0x2f, 0x5c, 0x7c, 0x3f, 0x2a]);

// Names Windows keeps for devices, with or without an extension. It takes
// the superscript digits one, two and three for COM and LPT too.
const DIGITS = ['0', '1', '2', '3', '4', '5', '6', '7', '8', '9', ...[0xb9, 0xb2, 0xb3].map((c) => String.fromCodePoint(c))];
const DEVICES = new Set(['con', 'prn', 'aux', 'nul', ...DIGITS.flatMap((d) => ['com' + d, 'lpt' + d])]);

// Windows counts a name in UTF-16 units, as JavaScript does, and most
// programs open no path of 260 or more.
export const MAX_NAME = 255;
const MAX_PATH = 259;

// Windows drops trailing dots and spaces, which would change the extension.
const trimTail = (s) => s.replace(/[. ]+$/, '');

// cutName cuts a long name in the middle of its base, so it keeps its
// extension, and never through a character.
export function cutName(name, max) {
  if (name.length <= max) return name;
  const ext = /(?<!^)\.[^.\s]{1,23}$/.exec(name)?.[0] ?? '';
  let end = max - ext.length;
  if (/[\ud800-\udbff]/.test(name[end - 1])) end--;
  return trimTail(name.slice(0, end)) + ext;
}

// cleanFileName returns the name as it is shown and saved.
export function cleanFileName(name) {
  const kept = [];
  for (const ch of String(name ?? '')) {
    if (!hidden(ch)) kept.push(RESERVED.has(ch.codePointAt(0)) ? '_' : ch);
  }
  let s = trimTail(kept.join('').replace(/\p{Zs}+/gu, ' ').trimStart());
  if (!s) return 'file';
  // A desktop.ini tells Explorer how to draw the folder it lies in.
  if (DEVICES.has(s.split('.')[0].trimEnd().toLowerCase()) || s.toLowerCase() === 'desktop.ini') s = '_' + s;
  return cutName(s, MAX_NAME);
}

const words = (s) => s.trim().split(/\s+/);

// Kinds Windows acts on by itself, or shows without their extension: a
// shortcut's icon is fetched from wherever it says as soon as its folder is
// shown, and "invoice.pdf.pif" shows as "invoice.pdf".
const ACTS = new Set(words(`lnk url website scf pif local appref-ms library-ms search-ms searchconnector-ms accountpicture-ms
  shs shb xnk desklink mapimail mydocs zfsendtotarget`));

// Kinds that run a program or change the computer when they are opened, on
// Windows as it comes or with a program many have.
const RUNS = new Set([...ACTS, ...words(`
  exe com scr bat cmd msi msp mst msu msix msixbundle appx appxbundle appinstaller application gadget xbap jnlp jar
  js jse vbs vbe wsf wsh wsc ws sct hta ps1 psm1 ps1xml psc1 psc2 cdxml msh py pyc pyo pyw pyz pyzw sh rb rbw pl tcl ahk au3
  dll cpl ocx sys drv xll wll xla xlam ppa ppam ade adp mde accda accde iqy oqy dqy rqy slk
  apk aab app pkg run bin elf appimage
  reg inf ins isp msc chm hlp job rdp theme themepack deskthemepack settingcontent-ms ppkg printerexport webpnp
  diagcab diagcfg diagpkg msrcincident
  iso img vhd vhdx`)]);

const extension = (name) => (name.includes('.') ? name.slice(name.lastIndexOf('.') + 1).toLowerCase() : '');
// Windows takes an extension like .{20D04FE0-3AEA-1069-A2D8-08002B30309D} for
// one of its own objects.
const OBJECT = /^\{[0-9a-f-]{36}\}$/;

// actsAlone says whether Windows does something with a file of this name
// before anyone opens it.
export const actsAlone = (name) => ACTS.has(extension(name)) || OBJECT.test(extension(name));

// canRun says whether opening a file of this name can run a program or
// change the computer.
export const canRun = (name) => RUNS.has(extension(name)) || OBJECT.test(extension(name));

// What a name ends in so that Windows does nothing with the file.
const TAIL = '.download';

// nameToSave returns the name a file is offered under in folder: one that
// Windows leaves alone, and short enough for other programs to open it there.
//
// The name it is saved under decides, not the one that was sent: cutting
// "invoice.url. . . Z" to the room there is can leave "invoice.url", or a
// program where the window, which shows the whole name, warned of none (F18).
export function nameToSave(name, folder) {
  const clean = cleanFileName(name);
  const room = Math.max(64, Math.min(MAX_NAME, MAX_PATH - folder.length - 1));
  const cut = cutName(clean, room);
  if (!actsAlone(cut) && (!canRun(cut) || canRun(clean))) return cut;
  return cutName(clean, room - TAIL.length) + TAIL;
}
