// How late it is, for deleting what has an age. A computer's clock can be
// wrong, or jump by a year, and what it deletes then is gone for good. So the
// app also keeps the time its server last gave, the Date of its answers, and
// carries it on by itself from there.
//
// Carried on, it counts what passed on this computer's clock. A stretch the
// app did not see in steps, because it was closed, the computer slept or the
// clock jumped, counts as one day at once, and in full only once the app has
// seen thirty more days pass. The next answer of the server sets it right.
//
// The state is {at, clock, gaps}: the time it was when this computer's clock
// showed clock, and the stretches not counted in full yet, each {ms, wait}.
export const DAY = 24 * 60 * 60 * 1000;
// A clock a year ahead keeps the app from its server too, as every
// certificate has ended by it. So the wait is long: a month of use, in which
// someone sets the clock right, and not a week (C69).
const SEEN = 30 * DAY;

// heard is the state as the server gives the time.
export const heard = (server, clock) => ({ at: server, clock, gaps: [] });

// passed is the state once this computer's clock shows clock.
export function passed(t, clock) {
  const went = clock - t.clock;
  if (went < 0) {
    // The clock was put back: that much of what it jumped over before never
    // passed, the latest first.
    let back = -went;
    const gaps = [];
    for (const g of [...t.gaps].reverse()) {
      const ms = Math.max(0, g.ms - back);
      back -= g.ms - ms;
      if (ms) gaps.unshift({ ...g, ms });
    }
    return { at: t.at, clock, gaps };
  }
  const seen = Math.min(went, DAY);
  let at = t.at + seen;
  const gaps = [];
  for (const g of t.gaps) {
    if (g.wait > seen) gaps.push({ ms: g.ms, wait: g.wait - seen });
    else at += g.ms;
  }
  if (went > seen) gaps.push({ ms: went - seen, wait: SEEN });
  return { at, clock, gaps };
}

// whole is the time with every stretch counted in full: what it is if this
// computer's clock only went on since the server's last answer. It deletes
// nothing: it dates what the person does, and tells how far the clock is off.
export const whole = (t) => t.at + t.gaps.reduce((n, g) => n + g.ms, 0);
