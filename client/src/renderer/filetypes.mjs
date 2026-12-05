// What kind of file a name is, for its icon. Only the name's extension is
// read; nothing is asked of Windows or of the network. Windows' own icons
// would come from icon handlers that other programs install, loaded into
// the app for an extension a stranger chose, so Mohur draws its own.

const KINDS = {
  pdf: ['pdf'],
  doc: ['doc', 'docx', 'docm', 'dot', 'dotx', 'odt', 'ott', 'rtf', 'pages', 'wpd', 'wps', 'epub'],
  text: ['txt', 'text', 'md', 'markdown', 'mdx', 'adoc', 'asciidoc', 'asc', 'rst', 'org', 'tex', 'log', 'nfo', 'eml', 'msg', 'ics', 'vcf'],
  sheet: ['xls', 'xlsx', 'xlsm', 'xlsb', 'ods', 'csv', 'tsv', 'numbers'],
  slides: ['ppt', 'pptx', 'pptm', 'pps', 'ppsx', 'odp'],
  code: ['js', 'mjs', 'cjs', 'jsx', 'ts', 'tsx', 'mts', 'cts', 'py', 'pyw', 'ipynb', 'go', 'rs', 'java', 'kt', 'kts', 'scala', 'groovy', 'gradle',
    'c', 'h', 'cc', 'cpp', 'cxx', 'hpp', 'hh', 'cs', 'fs', 'vb', 'swift', 'm', 'mm', 'rb', 'php', 'pl', 'pm', 'lua', 'r', 'dart', 'ex', 'exs', 'erl',
    'hs', 'clj', 'zig', 'nim', 'jl', 'sql', 'sh', 'bash', 'zsh', 'fish', 'ps1', 'psm1', 'psd1', 'html', 'htm', 'xhtml', 'css', 'scss', 'sass', 'less',
    'vue', 'svelte', 'astro', 'json', 'jsonc', 'json5', 'yaml', 'yml', 'toml', 'xml', 'xsd', 'xsl', 'ini', 'cfg', 'conf', 'env', 'properties',
    'proto', 'graphql', 'gql', 'tf', 'hcl', 'nix', 'cmake', 'mk', 'diff', 'patch', 'asm', 's', 'wasm', 'wat', 'sol', 'dockerfile', 'makefile'],
  image: ['png', 'jpg', 'jpeg', 'jfif', 'gif', 'webp', 'bmp', 'tif', 'tiff', 'heic', 'heif', 'avif', 'svg', 'ico', 'psd', 'ai', 'eps', 'raw',
    'cr2', 'cr3', 'nef', 'arw', 'dng', 'xcf', 'sketch', 'fig'],
  audio: ['mp3', 'wav', 'flac', 'ogg', 'oga', 'opus', 'm4a', 'aac', 'wma', 'aif', 'aiff', 'mid', 'midi', 'amr'],
  video: ['mp4', 'm4v', 'mov', 'mkv', 'avi', 'webm', 'wmv', 'flv', 'mpg', 'mpeg', '3gp'],
  archive: ['zip', '7z', 'rar', 'tar', 'gz', 'tgz', 'bz2', 'tbz', 'xz', 'txz', 'zst', 'lz', 'lzma', 'cab', 'jar', 'war', 'ear', 'deb', 'rpm', 'nupkg', 'whl'],
  program: ['exe', 'msi', 'msix', 'msixbundle', 'appx', 'appxbundle', 'bat', 'cmd', 'com', 'scr', 'pif', 'vbs', 'vbe', 'jse', 'wsf', 'wsh', 'hta',
    'lnk', 'url', 'reg', 'cpl', 'dll', 'sys', 'msp', 'apk', 'aab', 'app', 'pkg', 'run', 'bin', 'elf', 'appimage', 'xlam', 'ppam', 'chm'],
  key: ['pem', 'crt', 'cer', 'der', 'key', 'p12', 'pfx', 'p7b', 'p7c', 'csr', 'pub', 'gpg', 'pgp', 'sig', 'kdbx', 'jks', 'keystore', 'ovpn'],
  font: ['ttf', 'otf', 'woff', 'woff2', 'ttc', 'fon'],
  disk: ['iso', 'img', 'dmg', 'vhd', 'vhdx', 'vmdk', 'vdi', 'qcow2', 'ova', 'ovf'],
};
const BY_EXT = new Map();
for (const [kind, exts] of Object.entries(KINDS)) for (const e of exts) BY_EXT.set(e, kind);

// Labels shorter than the extension, where one is usual.
const LABELS = { markdown: 'MD', asciidoc: 'ADOC', jpeg: 'JPG', jfif: 'JPG', tiff: 'TIF', midi: 'MID', mpeg: 'MPG', yaml: 'YML',
  dockerfile: 'DOCK', makefile: 'MAKE', msixbundle: 'MSIX', appxbundle: 'APPX', appimage: 'APP', keystore: 'KEY', numbers: 'NUM',
  properties: 'PROP', ipynb: 'NB' };

const LETTERS = /^[a-z0-9]+$/;

// fileKind returns the icon's kind and the short label written on it.
export function fileKind(name) {
  const base = String(name || '').toLowerCase();
  const dot = base.lastIndexOf('.');
  let ext = dot > 0 ? base.slice(dot + 1) : '';
  // A few names are a kind by themselves.
  if (!ext && (base === 'dockerfile' || base === 'makefile')) ext = base;
  if (!ext || ext.length > 12 || !LETTERS.test(ext)) return { kind: 'other', label: 'FILE' };
  const kind = BY_EXT.get(ext) || 'other';
  const label = (LABELS[ext] || ext.toUpperCase()).slice(0, 4);
  return { kind, label };
}

// The kinds with an icon of their own; the others are drawn as a plain page.
export const FILE_KINDS = ['other', ...Object.keys(KINDS)];
