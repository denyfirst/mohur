// The window's own address, mohur://app/, holds the page's files and nothing
// else. Opened as file: pages, they could also name any other file on this
// computer or on a Windows share, and need rights that Electron's makers
// advise to switch off (S40).
import path from 'node:path';

export const SCHEME = 'mohur';
export const PAGE = `${SCHEME}://app/index.html`;

const TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.woff2': 'font/woff2',
};

// pageFile gives the name and the type of the page's file that a request asks
// for, or null when it asks for anything else.
export function pageFile(method, url) {
  const m = method === 'GET' && /^mohur:\/\/app\/([a-z-]+(\.[a-z0-9]+))$/.exec(url);
  return m && TYPES[m[2]] ? { name: m[1], type: TYPES[m[2]] } : null;
}

// servePage answers the window's requests from dir. read gives a file's bytes.
export function servePage(dir, read) {
  return async ({ method, url }) => {
    const f = pageFile(method, url);
    let body = null;
    if (f) try { body = await read(path.join(dir, f.name)); } catch { /* no such file */ }
    if (!body) return new Response(null, { status: 404 });
    return new Response(body, { headers: { 'Content-Type': f.type, 'X-Content-Type-Options': 'nosniff' } });
  };
}
