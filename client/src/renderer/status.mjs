// What the window says when something other than the network keeps this
// computer from its server, and when this computer's clock is off its
// server's (C101). Apart from app.mjs, so tests can read it.

// TROUBLE is the status for each kind of trouble the engine gives.
export const TROUBLE = { refused: 'Refused', key: 'Key changed', date: 'Certificate problem', certificate: 'Certificate problem' };

// troubleText is the bar under the status. A date is given with its year,
// as a wrong year is what a wrong clock may show.
export function troubleText(t) {
  switch (t.kind) {
    case 'refused':
      return `Your server refuses this computer: ${t.text || 'Refused.'} Mohur asks again every few minutes, and when you come back to this window.`;
    case 'key':
      return "Your organization's server now gives a key other than the one this computer joined with, so nothing is sent or read here. Ask your admin whether the server was set up again.";
    case 'date': {
      const day = new Date(t.date).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' });
      return `Your server's certificate is not valid on this computer's date, ${day}. If that date is wrong, set this computer's clock right, and Mohur connects when you come back to it. If it is right, tell your admin that the certificate needs renewing.`;
    }
    default:
      return 'This computer does not trust the certificate your server showed, so nothing is sent or read. A network that looks into secure connections, as some offices and hotels have, can cause this. Tell your admin.';
  }
}

// clockText says how far this computer's clock is from its server's: ahead
// when off is above 0.
export function clockText(off) {
  const ms = Math.abs(off);
  const amount = ms < 90 * 60000 ? `${Math.round(ms / 60000)} minutes`
    : ms < 48 * 3600000 ? `about ${Math.round(ms / 3600000)} hours` : `about ${Math.round(ms / 86400000)} days`;
  return `This computer's clock is ${amount} ${off > 0 ? 'ahead of' : 'behind'} your server's. Times on messages, here and on those you send, follow this computer's clock. Set it right in your computer's settings.`;
}
