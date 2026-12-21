// groupPeople groups the list of people by domain, never by name, as a
// partner may call itself anything, this organization's name too (S36):
// colleagues first, under this organization's name, then each partner under
// its name and its domain, by name and then by domain. Within a group, people
// keep the order they are given in. Apart from app.mjs, so tests can read it.
export function groupPeople(people, myOrg) {
  const groups = new Map();
  for (const p of people) {
    const key = p.own ? null : String(p.domain);
    if (!groups.has(key)) groups.set(key, { name: p.own ? myOrg : String(p.org), domain: key, items: [] });
    groups.get(key).items.push(p);
  }
  return [...groups.values()].sort((a, b) => (a.domain !== null) - (b.domain !== null) || a.name.localeCompare(b.name) || String(a.domain).localeCompare(String(b.domain)));
}
