# Several devices per person

Proposed on 10 December 2026. A phone app comes later, as the
[product plan](../PRODUCT-PLAN.md) says. The
server's part, the app's and the admin pages are built, as "A person's
devices" in [ARCHITECTURE.md](../ARCHITECTURE.md) describes, and
ARCHITECTURE.md now takes over what this document decides. On 11 December 2026
the code passed a test on lab servers, with two computers on each side, and was
released as v0.2.0. The same day it passed the same test on two real servers.

## What a device is

A device is one copy of the Mohur app, with keys of its own:

- a libsignal identity key, for messages;
- an Ed25519 sign-in key, for its server.

The app makes both on the computer when it joins, and their private halves
never leave it. They are kept in the app's encrypted store, whose key the
operating system keeps for that user.

The organization then signs a device certificate (`mohur/device/v1`). It holds
the address, the person's name, a device number, both public keys and the time.
A server signs in a device only by its sign-in key. A partner encrypts to a
device only when its certificate checks out against the pinned organization key.

No hardware is involved. Mohur reads no MAC address, serial number or hardware
id, and sends none:

- such a number can be changed or copied by anyone, so it proves nothing;
- a key cannot be shown without being held;
- a hardware id would also tell the server more than it needs.

As a result, the app installed again on the same computer is a new device. So
is the app under a second Windows user.

## Today

Each person has one device:

- The server keeps one `Device` per person. A person on a new computer needs
  the admin's **New device**: it removes the old device and makes a new invite
  in the same change. Until they join again, their conversations stay
  readable for colleagues and partners.
- Partners see "has a new device". Their app replaces the pin for that address
  and drops its sessions.

The rest is already built for more than one device:

- a directory entry lists devices;
- an envelope names the device it is for and the device it is from;
- device numbers are never given out twice;
- waiting mail is handed out per device.

## Decisions

### 1. At most five devices

Each message is encrypted once for every device that gets it:

- up to five for the recipient;
- four more for the sender's other devices.

That makes nine envelopes, well under the 32 one send may carry. Five covers a
work computer, a laptop and a phone, with room for a spare. Each device is one
more place a key can leak, and more are rarely needed.

### 2. The first device joins by invite; others are added from a device the person already has

The first device joins as today, with the admin's invite. Any further one is
added by the person:

1. On a device they use, **Devices → Add a computer** shows a one-time code. It
   works once, for ten minutes.
2. On the new computer, **Add this computer to my account** asks for the code.
   The new computer makes its keys and sends their public halves with the code.
3. The device that showed the code asks: "Add DESKTOP-7Q2 to your account? It
   will get your messages from now on." Both screens show the same six-digit
   number, worked out from the code and the new computer's keys.
4. **Add** signs the new device's address, name and public keys with the
   approving device's sign-in key (`mohur/link/v1`). The server checks that
   signature against the approving device's certificate, and only then signs
   the new device's certificate.
5. **Cancel**, a different number or ten minutes without **Add** add nothing.
   Once added, the new computer may be away for longer: it finishes when it
   is back.

Why it works this way:

- **The person approves every addition, on a device they hold.**
- **An overheard code is not enough.** Someone who learns the code still needs
  the person to press **Add**, and the numbers on the two screens would differ.
  A code also works only once, so if someone else spends it first, the real new
  computer is refused and the person sees that something is wrong.
- **No request to the admin** for an ordinary second computer.

The admin can no longer add a device next to a person's devices. **New device**
stays for a person who lost every device: it removes all of them and sends a
new invite, which the person and their partners both notice.

Partners do not check the approval signature themselves; the server does. The
organization already vouches for its people: it signs every device and can
always replace them all with New device. A chain that partners checked would
need the certificates of devices removed long ago, and it would guard only
against the organization itself, which this design trusts. What protects the
person against it is that every addition is visible (decision 4).

### 3. Messages go to every device, and nothing old is copied

**Sending:**
- The sender's app encrypts each message for every current device of the
  recipient, and for the sender's own other devices. One send carries them all.
- The sender's own devices get the message as something they sent, so a
  conversation reads the same on each.
- A message waiting in the outbox is encrypted again at each try, for the
  devices current then.
- Since 20 December 2026, the app says whose devices a message must all
  reach, and the server refuses one that leaves a device out and names it.
  Before, a computer added a moment ago missed, without a word, what came
  from apps that had not read the directory since.

**Files:**
- A file is uploaded once. The recipient's devices fetch it, and so do the
  sender's own devices: a server lets a person's devices fetch files that
  person sent.

**Receipts and settings:**
- A message counts as delivered when the first of the recipient's devices
  takes it, and as read when the first reads it.
- Reading, blocking and unblocking on one device are passed to the person's
  other devices, encrypted like messages. The whole list of blocks follows
  whenever the person's devices change, and once a week, so a device added
  later has it too.

**A new device starts empty.** No conversation history is copied to it. Copying
it would move every past message to a new machine in one go: the largest leak
the design could have. Leaving it out also keeps the protocol as it is.

### 4. Every addition is visible

- **The person's other devices** say: "A computer was added to your account:
  DESKTOP-7Q2, on 10 December at 14:02. If this was not you, remove it and tell
  your admin." A **Remove** button is next to it.
- **Partners** see the notice they already see: "Aylin added a device. It was
  confirmed by alpha.denyfirst.dev."
  - It is theirs to see because their own words now reach one more device.
  - A partner does not run that organization's server, so this line is how a
    device added there in secret still shows. Whoever added it might be someone
    who broke into the server, or an admin acting in bad faith. The partner can
    then ask the person by another way.
  - The notice is one line in the conversation. Nothing has to be pressed.
  - It does not name the computer, whose name can say more than it needs to.
- Since 20 December 2026, a removed device that comes back is told of each
  time too, to partners and colleagues in the conversation and to the person
  as a notice. Before, it came back without a word, so whoever ran the
  server could let a stolen device read for a while and take it away again.
- **The admin's People page** lists each person's devices: their names, when
  each was added and by which device, the app version and the last sign-in.

### 5. Removing a device

- A person removes a device from any of their devices, under **Devices →
  Remove**. That includes the device itself, with **Remove this computer**. The
  admin can remove one from the People page.
- A removed device is signed out at once. Its waiting mail is dropped, and its
  number is never used again.
- The next time it contacts the server, it is told, and it deletes its keys and
  conversations. A removed device is lost, stolen or replaced, so this happens
  every time, whatever the organization chose for people who leave.
- Since 20 December 2026, removing one is signed with the removing device's
  sign-in key, and a device that another of the person's devices removed hides
  its conversations for seven days before it deletes them. Either of the two
  could be the stolen one. If the stolen one removes the others, the person is
  told on them which device did it, the admin sees it, and New device with
  Join again brings everything back; before, the conversations were lost.
  The cost is that a stolen device the owner removed holds the conversations,
  hidden, for those days, where someone who takes its files apart could find
  them. They could before too, by keeping it offline. When the admin removes
  it, it deletes everything at once, and the app says so before removing one.
  Considered and not taken: that a device cannot remove one added before it. A
  person whose older laptop is stolen could then no longer sign it out
  themselves, which is when it matters most.
- Partners stop encrypting to it once the directory no longer lists it. They
  get no notice: fewer devices take nothing from anyone.
- Removing someone's last device works like New device. It needs the admin.

### 6. Pins become a set

- An app pins every device of a person by address and device number, with its
  identity key and issue time.
- Device numbers are never reused. So a known number with a different key is
  refused, as an older certificate is refused today.
- A device that leaves the list gets nothing more. Its key and session stay,
  so what it sent before still opens, and only the list brings it back.
- Since 20 December 2026, what comes from such a device says so, and 31 days
  after it went nothing from it is taken. Mail waits on servers for 30 days
  at most, so by then only someone else who holds the device can be sending.
  Considered and not taken: refusing it all at once. What the person wrote
  just before they removed the device would then be lost, without either of
  the two learning of it.

### 7. The server

- **People.** A person keeps a list of devices. When the store is opened, the
  one `Device` of today becomes the first entry.
- **Waiting mail** is kept per device, each with its own bound, and handed
  out per device. A device acknowledges only its own envelopes; today any
  device of the person could acknowledge another's.
- **Keys and the directory.** The keys answer has one bundle per device. The
  directory lists devices oldest first.
- **Federation.** Mail for a device that is no longer listed is taken and
  dropped, like mail whose time is over. So held mail never waits for a removed
  device.
- **Link codes** are stored hashed, like invites, and their use is
  rate-limited.

### 8. Every app and server moves at once

0.1.6 apps understand one device per person:
- they use the first device listed;
- a message from a second device replaces their pin for that person;
- the next directory read then refuses the older first device and drops the
  person from the list.

Mixing old and new apps would break conversations without a word, so the
release that brings several devices moves everything at once:

- **Apps.** It raises `OldestApp` to its own app version, and older apps are
  asked to update.
- **Federation version.** Federation requests are signed under `mohur/fed/v2`.
  An older server cannot check such a signature, so it refuses the request.
  Answers carry a `Mohur-Fed: 2` header, so a newer server can tell that
  refusal apart and its Partners page says "domain must update Mohur".
  Only the older one's own refusal counts: a 403 without the header, as JSON
  saying exactly `Refused.`. A firewall's 403 is not taken for it.
- **Mail across the gap waits.** A newer server holds mail for an older one, as
  it does for a partner that cannot be reached. It answers an older server with
  503 and the same words, so a 0.1.6 server holds its mail as well. Either
  way, mail waits at most 30 days. Servers from 0.1.0 to 0.1.5 hold none:
  their apps encrypt the message again at every try, and after about a week
  the newer side can no longer open that conversation, until a new session
  starts. Such a partner must update within days, straight to the latest
  release. Its admin sees none of this on their own pages, so the newer side's
  Partners page gives its admin the words to send them.

Mohur has no users yet, so one clean step is simpler and safer than a period
where both kinds of app have to work together.

### 9. Phones later

A phone app follows the same model. It is added with a code from a computer,
where a QR code saves typing it.

## Not in this step

- Copying conversation history to a new device.
- An organization setting that makes each new device wait for the admin.
- Groups, and more than one person on one device.

## Parts

Each part has success, refusal, malformed-input and abuse tests, and sabotage.

1. **Server**, in two pull requests:
   - 1a: the device list and its conversion, delivery and acknowledgement per
     device, keys and the directory for every device, files for one's own
     devices, and `mohur/fed/v2`;
   - 1b: link codes and approvals, and removing one device.

   `OldestApp` rises in the pull request that sets the release's app version,
   so apps built from source keep working until then.
2. **App:**
   - adding and removing devices, and the Devices page;
   - sending to every device, with copies for the person's own;
   - pins as a set;
   - passing reads and blocks to the person's other devices;
   - a removed device deleting what it holds.
3. **Admin pages:** devices on the People page, and removing one.
4. **Test and release:** two real servers with two computers each, then a
   release. The user tags it.

## Risk that stays

- **The organization can still give a person a device.** Whoever runs the
  organization's server can do it, in two ways:
  - with New device, which removes the person's own devices, so the person
    notices;
  - by listing a device to partners that the person's own apps are not shown.

  In both cases partners see the new-device notice. This is today's model:
  the organization vouches for its people.
- **A device left unlocked can add others.** Every device of the person and
  everyone they write with see each one, and a person adds at most ten in a
  day. So whoever is at it needs twelve days for the person's 127 numbers,
  after which the admin has to invite them under a new user name.
- **A stolen device that is unlocked can remove the others first.** It then
  gets the person's new mail until the admin presses New device. Their other
  computers say what happened and lose nothing meanwhile.
- **Keys are as safe as the computer's user account.** Anyone who can sign in
  as that Windows user can copy them. Disk encryption and a good password
  matter.
