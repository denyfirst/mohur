// groupPeople groups the list of people by domain, never by name, as a
// partner may call itself anything, this organization's name too (S36):
// colleagues first, under this organization's name, then each partner under
// its name and its domain, by name and then by domain. Within a group, people
// keep the order they are given in. held are the partners whose key is not
// confirmed: each has a group too, with why its people are not listed (C63).
// Apart from app.mjs, so tests can read it.
export function groupPeople(people, myOrg, held = []) {
  const groups = new Map(held.map((h) => [h.domain, { name: h.name, domain: h.domain, items: [], held: heldText(h) }]));
  for (const p of people) {
    const key = p.own ? null : String(p.domain);
    if (!groups.has(key)) groups.set(key, { name: p.own ? myOrg : String(p.org), domain: key, items: [] });
    groups.get(key).items.push(p);
  }
  return [...groups.values()].sort((a, b) => (a.domain !== null) - (b.domain !== null) || a.name.localeCompare(b.name) || String(a.domain).localeCompare(String(b.domain)));
}

// heldText says why a partner's people are not listed: its key is not
// confirmed, as DNS did not answer ('down') or as its record does not give
// that key. seen says whether this computer trusted an earlier key of it.
export function heldText({ name, domain, why, seen }) {
  if (why === 'down') {
    return `This computer could not check the ${seen ? 'new ' : ''}key of ${name}, as DNS did not answer about ${domain}. Its people are listed once it can. Mohur tries again when you come back to this window; Refresh tries now.`;
  }
  return `${domain}'s DNS record does not give the ${seen ? 'new ' : ''}key your server has for ${name}, so this computer does not trust it. Its people are listed once the record gives it. Tell your admin.`;
}
