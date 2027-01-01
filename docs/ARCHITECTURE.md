# Mohur architecture

Mohur lets two organizations that each run their own server talk privately.
People exchange end-to-end encrypted one-to-one messages and files. Servers
carry ciphertext only. There is no central Denyfirst service.

The design goal is the strongest protection that a person never has to think
about. Every check below runs automatically. A person sees a question only
when something real happens, such as a partner's key changing.

## Parts

| Part | What it is | Holds |
|---|---|---|
| `mohurd` | One Go binary per organization: admin web pages, client API, federation API | Organization signing key, employee list, partner list, queued ciphertext |
| Mohur desktop app | Electron app with the official libsignal library | The person's message keys, sessions and history, sealed by the operating system |

The admin pages are served by `mohurd`. Messages are never read or written in a
browser: code that a server can change must not see plaintext, so the desktop
app is a separately signed program and talks only to its own organization's
server.

## Trust in four facts

1. **Domain.** One DNS TXT record proves the organization controls its domain
   and publishes its signing key and server address:

   ```
   _mohur.example.com  TXT  "v=mohur1 server=mohur.example.com key=<base64url Ed25519 public key>"
   ```

   The admin adds it once and presses **Check**. The server name must be the
   domain itself or a name under it, so a spoofed answer that points elsewhere
   is refused. A domain has at least two labels, the last of them no number:
   `127.1` or `0x7f.1` in a URL is the address 127.0.0.1. Exactly one record
   may start `v=mohur1`: with two, such as an old one left after Mohur was
   set up again, partners refuse the domain rather than let whoever answers
   DNS choose. Check, and a partner's Connect, say which is wrong: no record,
   more than one, one that cannot be read (such as one pasted with quotes),
   or DNS that did not answer. A check DNS gave no answer to changes nothing,
   so a resolver failing for a while does not mark a right domain as
   unverified.

2. **Organization.** `https://<server>/.well-known/mohur` returns the domain,
   display name, server and key, signed by that key, over verified TLS. Mohur
   trusts a partner only when the TXT record, the TLS certificate and the signed
   document all name the same key. An attacker needs both the domain's DNS and a
   valid certificate for a name under it.

3. **Connection.** An admin types the partner's domain and presses **Connect**.
   The partner's admin sees the request, already verified the same way, and
   presses **Accept**. Each side pins the other's key. That is the whole
   procedure: one click on each side, no codes to read aloud. A security code is
   available under Details for anyone who wants to compare it.

   Requests come from organizations no one here chose, so what they can hold
   is bounded. Each owner of domains (the domain a name is registered under,
   by the public suffix list's ICANN rules, so a1.evil.com and a2.evil.com,
   or two free names of one DNS provider, are one owner) has at most one
   request waiting; 200 wait at most in all; and a request unanswered for 30
   days goes. **Decline** refuses that owner's requests for 30 days, unless
   this side connects to one of its domains first. An organization refused
   because too many requests wait is told so, and to ask the admin to answer
   them.

   A request counts only for the key it came with. When the asker sets up its
   server again before an answer, neither Accept nor Connect here makes a
   connection from it. The asker's admin asking again replaces it, and so
   does the admin here pressing Connect, which sends a request the other way
   with the new key. No one has to decline it, which would refuse that owner
   for 30 days.

   Checking a request means looking up the asker's domain and fetching its
   server's document, which anyone can make this server do. So that lookup
   reaches only a public address on port 443, whatever
   `--allow-private-partners` says: never a private, shared, reserved or NAT64
   address, or another port. At most 16 run at once and 120 start a minute,
   all together. One source, an IPv4 address or an IPv6 /48, has one at a time
   and starts six a minute, and each ends within ten seconds, so one outsider
   with a slow server cannot keep everyone else out. Past that the asker hears
   to try again, its request is sent again later, and the journal says so once
   a minute. Someone who asks from many sources at once can still take every
   place; the admin here pressing Connect needs none of them, and connects
   both once the other side accepts. A partner this side's admin added, asking
   with the key it is known by, is looked up as the admin's own lookups are;
   the key is checked first, so no one else learns whom the admin added. An
   asker elsewhere, such as on a private network, is told so: its request
   stays, and the other admin adding it connects both. The asker's Partners
   page says that the other admin has to, after a Connect, after a new key is
   accepted, and when a request got through only later.

   Both sides end up agreeing. The answer to Connect is read: if the partner
   had asked first, both are connected at once. If the partner had taken its
   request back meanwhile, its server has this side's request instead: the
   connection begun here becomes that request, and the admin is told that the
   partner's admin has to accept it. A request, acceptance, decline or removal
   that cannot be delivered now is kept and sent again, after 30 seconds and
   then twice as long each time, at most every ten minutes, for 30 days; the
   Partners page says when one has not reached the partner yet. A request
   counts as unanswered 30 days after the partner took it, when it is dropped
   there, or 30 days after it was made if it never got through. The Partners
   page then says **No answer** and offers **Ask again**, which sends a new
   one. Cancelling a request that went unanswered, or that the partner could
   not take, tells the partner once and owes nothing. A request the partner
   refuses for good (a decline) is taken away here too. A notice goes only
   while it still fits this side's state, so a newer step makes an older one
   moot. A database from an earlier release sends this side's requests and
   acceptances once more on its first start, so pairs left one-sided by a lost
   notice agree again.

   When a connection ends here, the partner's key is kept for a year. A
   partner that never heard the end and writes again is told there is no
   connection, and ends its side: its held mail goes, and its people hear
   that their organization is not connected with this one, instead of mail
   waiting 30 days behind a refusal.

4. **Person.** An admin invites an employee. The invite is the domain plus a
   one-time code, valid for 72 hours. The desktop app verifies the domain as in
   2, creates the person's keys on the device and redeems the code. The server
   signs a device certificate with the organization key. Partners accept a
   device only with a valid certificate from the pinned organization key.
   A new invite never takes over someone already invited or joined: an admin
   renews an invite with New invite next to the person, which names that
   record, keeps the user name, and keeps the name of someone who had a
   device. The person, their code and the partners chosen for them are made
   in one change, or not at all. If the answer to a join is lost, the app
   sends the same invite again with the same keys and gets the same
   certificate; other keys are refused, and the spent invite is forgotten
   once it would have expired.

## Who can write to whom

Colleagues in one organization always see and can write to each other; that
needs nothing beyond their invites. With a partner, no one may write until an
admin chooses who on their own side may, so a new person is never shown to a
partner by surprise. The admin chooses in the same list from two places: per
partner (asked right after Connect or Accept, changeable any time) and per
person (on the People page, or in the invite itself). Each side decides only
for its own people, so two people can write to each other only when both
admins allow it.

The server enforces the choice, not the app. A partner receives only the
chosen people in its directory; this server refuses keys, messages and files
for anyone else here, and refuses to forward anything from them. Removing a
person also takes them off every chosen list, so nothing is inherited by a later
person with the same user name; a user name that someone joined with is never
given again (see Leaving).

The dialog that asks starts from who is chosen now, also right after Connect
or Accept, since an invite may have chosen someone before. What two admins
choose at once is never mixed (see Admin access).

Apps learn about changes at once. Each mail check carries a directory version;
it changes when people join or leave, a partner connects, disconnects or
changes its key, or an admin changes who may write. A change wakes every
waiting app, which then reads its contacts again. A server also sends its
connected partners a signed `POST /fed/v1/changed` when its own people change,
so their apps update too; without it, a partner's people are read again every
minute. The app also reads its contacts when its window comes to the front and
they are older than 15 seconds, and its Refresh button asks the server to read
partners' lists afresh. A server honours that for one person six times a
minute; beyond that the cached lists answer, so no app can make its server call
partners without limit.

A partner that is slow or cannot be reached holds up no one. The server reads
each partner's list with one request at a time, shared by everyone asking, and
answers a contacts read after at most four seconds for all partners together,
with the lists it holds; a read still running fills them for the next one. A
partner whose read failed is read again after a minute, then after twice as
long each time, at most ten minutes, and at once when it says its people
changed, its new key is accepted or it is connected again. A list read after a
partner was removed, or got a new key, is not kept. A partner's notice that
its people changed marks its list as old but keeps it, for when the partner
cannot be read, and reads it again once; the apps here are woken when that
read ends, so they find the new list ready. Notices that keep coming read
the partner and wake the apps at most once every ten seconds. A read that
was on its way when the list was marked old is not kept, and runs again.

A partner chooses what is in its list, and every certificate in it is a
signature to check. So a certificate or signed departure that comes again, the
same in every field, from the list checked last with the same key is not
checked again, and one bad device ends the check of its person. A list that
still took half a second or more to check rests: nothing reads that partner
again before 20 times as long has passed, at most ten minutes, whoever asks,
and the list held answers meanwhile. A notice that comes during the rest is
acted on when it ends. So checking one partner's lists takes at most about a
twentieth of one processor's time, whatever it sends.

The app checks each partner's key in its server's answer against the partner's
own DNS record, so its own server cannot quietly swap one. A key it holds and
trusts is not looked up again, so whoever answers this computer's DNS, as on a
café's network, can neither block nor change it. A key it does not hold, for a
partner it never saw or as a new key, is taken only when the partner's DNS
record, read from this computer, gives the same. Until then a partner never
seen is not taken, and one with a new key keeps the old one and is held:
nothing is written to it, its people are left as they were, and the
conversations there say why. In both cases the list of people shows the
partner by its name and domain with why its people are not listed: DNS did not
answer, or the record does not give the key the server has. The app looks
those partners up at once, waits at most five seconds, and looks them up again
at every read; a key a late answer gave is kept five minutes for the read that
comes next. It tells DNS that did not answer apart from a record that is
missing, more than one, or cannot be read, as servers do, and says which when
a person joins. It does not fetch a partner's signed document itself: it talks
only to its own server, a partner's server may be on a network it cannot
reach, and servers check that document over TLS already. So an admin who runs
both this organization's server and the DNS this computer uses can still give
a partner never seen a key of their choosing; a later change shows its line in
every conversation there. The app reads and checks the list while its messages
go on, and keeps polling for mail and sending while the list cannot be read,
trying again after 15 seconds.

A message whose sender the app cannot check now, as their organization's
key is not confirmed or the list could not be read, is acknowledged, so it
holds up no other mail on the server, and waits in the vault as it came: at
most 500 such messages, of 4 MiB in all, for 30 days by both clocks (see A
clock that is wrong). Each list read opens them in the order they came. One
whose sender still cannot be checked waits on, with any later from the same
sender behind it; one that the list shows is not from whom it says is dropped
with a line in the conversation, as is one past those bounds.

The app marks, in its encrypted vault, each message the person has seen, and
shows the rest as unread, in the list and in the window title. What is unread
goes by the order messages came in, not by a clock: one that goes back makes
no new message look read.

Someone the list no longer has stays in it while the conversation with them
holds a message, with what is unread, to be read but not written to: a person
between devices after New device, one who left while the app did not hear of
it, one a partner no longer lets this person write to, or anyone at a partner
that was disconnected, paused for a changed key, or no longer lets this person
write to it. The conversation says why, as far as the app can tell: a partner
its server leaves out of the list is not connected with this organization, or
does not let this person write to it; anyone else is not on the list now. They
are named as last confirmed, or by their address once nothing confirms it, as
after their organization set up its server again. A conversation of notices
alone is not listed, and goes once the person is on the list no more, unless
they left, are blocked or are at a partner whose key is not confirmed.

The app lists people by domain, never by name, as a partner may call itself
anything, this organization's name too. Colleagues, whose addresses are at
this organization's domain, come first under its name; each partner comes
under its name and its domain, so a partner named as another, or as this
organization, is listed apart and shows whose domain it is.

## Changed keys

A partner's key change pauses the connection, or our request, until an admin
accepts the new, again verified, key. Partners are checked every six hours,
and at start those not checked for as long; a partner that asks to connect
with a new key is paused at once and keeps its request. Accepting the key
asks the partner to connect again, as it set up its server again and may not
know us: if it asked, both are connected at once; otherwise its admin sees
the request. If the partner shows its earlier key again, the pause ends and
what was paused goes on as it was; a key that changed again since is shown
for review instead. A request from a partner that set up its server again
before an answer replaces its earlier one, or ours to it. A person's new
device is shown in their conversations as a notice; a device without a valid
certificate is refused outright.

A partner with a new key has set up its server again, and its people join it
again with new devices, numbered from 1. The app takes the new key only when
its server lists it, after the admin accepted it, and the partner's DNS record
gives the same key; a key its server gives alone holds the partner with the
old key, as above, and changes nothing else. It then forgets the devices it trusted there, their
numbers and the sessions with them, so nothing signed with the old key opens
and the devices the new server certifies are taken as new. Each conversation
at that partner stays, with a notice. What waited to go there is not sent,
as it was written before the change: it shows as not sent, with the reason.
Who left that partner and who is blocked stay so: a departure closed that
address in this app, and a rebuilt server does not open it again. A message
whose certificate does not match what the app holds, as one from the new
server before the app read its contacts again, makes it read them first. A
message that reading the contacts again takes out of the outbox, because the
partner set up its server again or the person left, is not tried again.

## A person's devices

The server keeps up to five devices per person, each with its own
certificate, keys and waiting mail. At most 10,000 envelopes, and 64 MB of
them, wait for one device, so a device nobody opens holds up none of the
person's others: a message goes to the devices that have room. No one
sender may take all of that room and keep everyone else's mail out: one
person, here or at a partner, may have a quarter of it, and all of one
partner's people together a half, as the partner's server could name as many
of them as it likes. The copies of what a person sent from another device
may take a half. Each envelope's key names its sender and its size, so this
is counted from what waits, and no count can come to differ from it. When
none of a recipient's devices has room for a message, a colleague's app is
told to wait and keeps it, and one from a partner is left out: the server's
journal names the partner, at most once a minute, and not the person. The
partner is not asked to try again, as the mail it kept would hold up
everyone else's behind it. A copy for one of the sender's own full devices
is only left out. The decisions behind this are in
[design/devices.md](design/devices.md). The app does its part, as "In the
app" below says. The People page lists each person's devices: the name, when
and from which device it was added, the app version on it and the day it last
signed in.

The first device joins with the admin's invite. Further ones are added by the
person, with a link code:

1. A device they use asks for a code (`POST /api/v1/devices/link`). The code
   works once, for ten minutes, and is stored only as a hash. A newer code
   replaces one not yet used, and none is made for someone with five devices.
2. The new computer sends its public keys with the code
   (`POST /api/v1/devices/link/ask`). That spends the code, whatever happens
   next: no other keys are taken with it. The same two keys may be sent
   again, after an answer was lost, and change nothing. A sign-in key one of
   the person's devices has or had is refused, and so is an identity key one
   has. An invite entered here, or a link code entered as an invite, is not
   spent while it works: the refusal says what it is and which choice on the
   first screen takes it.
3. Only the device that showed the code sees what was sent, and only it can
   approve. It signs the link, the person's address and the new computer's
   name and keys with its sign-in key (`mohur/link/v1`). The server checks the
   signature against that device's certificate, and only then signs a
   certificate for the new one.
4. The new computer takes its certificate
   (`POST /api/v1/devices/link/result`), by the sign-in key it sent. Once
   approved it counts as the person's, so it may come for it however late,
   until it first signs in or is removed. A computer whose network was down
   for a while would otherwise hear that it was not added, and leave a device
   in the list that no one uses.

Cancel, ten minutes or a newer code end a link that was not approved. One
person makes at most ten codes a minute. From one address, the server takes
ten codes a minute from new computers, and sixty questions about what became
of one. Those for a code it made count for that code alone, so nobody else at
the address uses them up.

A person adds at most ten computers in a day, removed ones counted. Past that,
no code is made and none is approved, and the log says so. Each computer takes
one of the person's 127 numbers for good, so someone at a computer left
unlocked, who could otherwise use them all up in minutes, would need twelve
days, while the person's other devices and everyone they write with see each
one. A New device from the admin starts the count anew.

A person removes any of their devices from any of them, that one included,
and the admin can remove one with Remove under it on the People page
(`POST /admin/api/people/devices/remove`). The app signs the person's address,
its own number and the number to remove with its sign-in key
(`mohur/remove/v1`), and the server checks that against the device's
certificate, so someone who only got hold of a session removes nothing. The
signature needs no time: a number is never given again, so it can do nothing
a second time. It goes in the `Mohur-Signature` header, which a server from
before it passes over; an app that sends none is told to update.

The last device stays: that takes New device, which removes them all and
makes a new invite in the same change. Until the person joins again,
colleagues and partners keep their conversations with them, to read, and
nothing can be sent. A message that waited in an app then waits on, and goes
to the new device once the person is on the list again. A removed device is signed out at once. Its waiting mail
and an unused code it showed are dropped, and its number is never given
again. Apps here and partners are told to read the directory again, and stop
encrypting to it. Mail on its way to the person meanwhile, such as what waited
on a partner's server, is taken and dropped too: it was encrypted to the old
device, and the new one could not open it. Its sender goes on seeing Sent, and
never Delivered, as for any device removed before it took its mail.

Numbers run from 1 to 127, the range the Signal library in the apps takes,
and are never given twice, a restore included (see Backups). Someone who used
all 127 adds no device: no invite, New device or link code is made for them,
and the admin removes them and invites them under a new user name.

The server keeps each removed device's number and sign-in key, the most
recent 100 per person, and keeps them in the departure if the person leaves.
When a removed device next signs in with its key, the server answers 410 with
`erase`: its app deletes what it holds and says the device was removed, and
when. This happens whatever the organization chose for people who leave, as a
removed device is lost, stolen or replaced, and also when its app is too old
for the server (see Updates).

When another of the person's devices removed it, the one that did may be the
stolen one, and the server cannot tell which is. So the answer also has
`held`, with a number of days, seven, and words that name the device that did
it and ask the person to tell their admin. The app then deletes its keys and
what waited to go out at once, hides the conversations from its window, and
deletes them after those days, also when they were set aside to join again.
If it joins the same organization again before that, they come back, as below.
An app from before this reads only `erase`. A device that the admin removed,
alone or with New device, or that removed itself, holds nothing. The server
keeps which device did it and both names until the person leaves, and the
People page shows the last five under the person's devices for 30 days, so
the admin can ask them.

A person or a device number the server does not know at all, as after a
restore from a copy made before they joined, gets 401 with `code: "unknown"`.
So does every other sign-in that proves no key: a known device signed with
another key, or a removed one that did not sign with the key it had. Each of
them takes one signature check, against a key nobody holds when the server
knows none, so no answer and no delay tells who has Mohur, or with how many
devices. Nothing is proved by that answer, so the app only says so, signs in
again only once a minute, and offers **Join again**, as a removed app does
too. Join again sets what the app holds aside and shows the join screen, for a
new invite or a code from another of the person's computers; until then the
person can go back to reading. Going back keeps the keys that may have gone
out with an invite or a code: the server may have added the computer though
its answer was lost, and takes that invite again only with the same keys. They
go once the app has joined, or once its server knows it again. A sign-in still
under way when a person joins again changes nothing after it: its session is
not kept, and a late removed answer does not stop the computer that joins
next. Joining the same organization brings back the conversations, read marks,
blocks and the keys the app trusted for people, those of its own organization
only under the same organization key, so a changed key is still noticed. The
old keys, sessions and anything still waiting to go out stay behind, the
waiting messages shown as not sent. Joining another organization deletes what
was set aside, as the app says first.

When the server cannot read or write what it keeps, as on a full disk, a
sign-in, joining and every call about devices answer 503 or 500 and say so.
They never answer then that the device is gone, that a code or an invite ran
out, or that the person has too many devices. Nothing is changed, and what
failed can be done again once the server can, with the same code or invite
while it lasts.

### In the app

- **Pins are a set.** The app pins each device of a person by number,
  with the identity key its certificate names. A number is never given to
  two devices, so a known number with another key is refused. A person has
  at most five pinned devices.
- **The directory decides the set.** A device the directory no longer
  lists gets nothing more. Its number, key and session are kept, the latest
  100 per person, with when it went, so what it sent before still opens;
  only the directory brings it back, and only with the key it had. This
  computer stays in its own set until its server says it was removed.
- **What a removed device sent says so.** A message from a device the
  directory listed and no longer lists shows "From a device Aylin no longer
  has" above it, and a copy from one's own "From a device you no longer
  have". It was on the way when the device was removed, or someone else
  holds the device now, with a server that still takes it in; the app
  cannot tell which, so it says what it knows. Mail waits on servers for at
  most 30 days in all. So 31 days after the app saw the device go, nothing
  from it is taken: the message is dropped and the conversation says that
  one came and was refused. The same 31 days end what comes from someone who
  left, from the day they left. A device known from its message or keys
  alone, which a directory read a little earlier does not have yet, is not
  called removed, but ends after the same time if no directory lists it.
- **Pins go with the list and with what the app holds.** Each read of the
  list drops the pins of people it does not name and of whom the app holds
  nothing: no conversation, session, block, departure, message waiting to be
  checked and none waiting to go. Those it holds only a session with, as with
  someone whose messages the organization's retention deleted, stay so that
  what they send opens if the list names them again, but no more than 200 of
  each organization: past that, those who left the list first go, their
  sessions with them. A list that names someone again whose pins are gone
  takes them as new. The people of a partner whose key is not confirmed are
  left as they were. So a partner naming new people at every read grows no vault. A
  change in the directory is read no sooner than 30 seconds after the last
  read, as a partner can change its own every 10 seconds and each read checks
  every certificate in it.
- **Every device gets each message.** The app encrypts a message for every
  device of the recipient, and a copy, naming the recipient, for each of the
  sender's other devices, and sends them in one request. A copy shows there
  as sent, and its file is fetched from the server. Receipts go to the other
  person only. When the server says the devices changed, the app reads the
  directory again and tries once more; when they changed again meanwhile, the
  message waits in the outbox.
- **No device is left out in silence.** The app says in the request whose
  devices the message must all reach, the recipient's, the sender's other
  ones or both (`?every=to&every=own`), and which of them it leaves out
  knowingly (`?without=to.3`), as when a device's keys do not check out. The
  server refuses a message that leaves out any other with 409 and the
  numbers of the devices missed, and takes nothing of it. Otherwise a person
  who added a computer would miss on it what comes from apps that have not
  read the directory since, and never know. Between people of one
  organization this is checked in the change that takes the message, so a
  device added at that moment is not missed either. For a person at a
  partner it is checked against the list the sender's server last read from
  there, which it reads again when the partner says it changed; until it
  has, a message can still leave out a device added a moment ago. A device
  the server lists and the app refuses, as one whose certificate does not
  check out, is named as left out from the second try on, so it stops no
  message. The request's address holds device numbers only, never who writes
  to whom. An app of version 0.2.0 asks for nothing and is answered as
  before, and a server of version 0.2.0 does not look at what is asked.
- **Reads, deleted messages and blocks are passed on.** Messages read or
  deleted on one device, and someone blocked or unblocked there, go to the
  person's other devices, encrypted like messages, and so does the whole list
  of blocks now and then, as "Blocking and reports" says. What another device
  passes on must name someone else, and be one of those kinds; anything else
  is dropped.
- **Additions are told of.** A device someone added shows as one line in
  the conversation with them, if there is one: "Aylin added a device. It was
  confirmed by alpha.denyfirst.dev." A device added to one's own account
  shows as a notice on the person's other devices, except the one that
  approved it, whose person pressed Add there, also when the answer to that
  was lost, and those added before a device joined. It says the
  computer's name and when it was added, with **It was me** and **Remove
  it**, and goes with its device.
- **So is a removed device that comes back.** A removed computer deletes its
  keys and joins again under a new number, so no one brings an old number
  back in the ordinary way. Someone who runs the organization's server, or
  broke into it, could: give a stolen device back for an hour and take it
  away again. The conversation says each time: "A device that was removed
  from Aylin's account is back. It was confirmed by alpha.denyfirst.dev.
  This is not usual: ask Aylin about it by phone or in person." More than
  once a day, the line says how many times. On one's own
  account the notice names the computer and says to remove it and tell the
  admin, also on the device that once approved it.
- **Adding a computer.** The device that shows the code keeps it in memory
  only. Both computers work out a six-digit number from the code and the new
  computer's two public keys (SHA-256 over `mohur/link-number/v1` and those
  fields, as signatures frame them). A computer that spent the code first
  sent other keys, so the numbers differ, and the real new computer is
  refused. The new computer takes only a certificate from its own
  organization for its own two keys. It keeps the code and its keys before it
  sends them, as the server may have them when no answer comes: it then shows
  its number and waits all the same, sends the same keys again until the
  answer is certain, and uses them again for the same code. New keys would
  leave the other computer asking to add one that no one has. Only the server
  says that a code is over, never a computer's own clock, which may be hours
  off. When the answer to **Add** is lost, the device that approved reads the
  person's list to learn whether the computer was added.
- **In the window.** **Your devices** lists the person's devices, with the
  one that added each and its app version, or that it has not connected yet,
  and removes any but the last, after a question that says what removing
  does. **Add a computer** there
  shows the code and waits; once a computer answers, it asks "Add NAME to
  your account?" with the number, and **Add** approves it. Closing it, or
  **Cancel**, ends the code. A new computer chooses **I use Mohur on another
  computer** instead of an invite, enters the code and shows the number
  until it is added, after a restart too.

## Leaving

An admin removes a person from the People page in one step. Someone who only
had an invite leaves nothing behind: the invite stops working and the user name
is free again. A withdrawal says it is one, so someone who joined with the
invite meanwhile is not removed, and the admin is told. For someone who joined:
- Their devices are signed out at once, and their place on every chosen list,
  their invites and everything waiting for them (messages and files) are
  deleted. Files they sent before stay until they expire, so the people they
  sent them to can still save them.
- The server keeps a departure for good: user name, display name, the day, the
  admin who removed them, the partners that could write with them then,
  whether their app is to delete what it holds, as chosen then, and the number
  and public sign-in key of each device they had, with the day and the device
  that removed it for one removed before. The user name is never given again,
  so no one is taken for them, and the keys let each of those devices, and
  nothing else, be told. The Server page and the privacy page say all of it.
- When one of their apps next signs in with the key it had, the server answers 410 and
  says that the organization removed them and on which day. The app says so,
  stops and keeps its conversations on that computer, unless the
  organization chose that a removed app deletes them (see Retention). It
  joins again only with a new invite or code (see A person's devices). Any
  other key for that address gets the same refusal as before.
- For 90 days, the server gives its own apps, and each partner in the departure
  (only those), the departure signed with the organization key
  (`mohur/left/v1`). A partner's directory carries it as an entry with no
  devices, which an older server simply skips. A server takes a partner's
  departure only for that partner's domain, checked against its pinned key, and
  at most 1,000 per directory. A partner never hears of someone it was not
  shown. The server signs the departures of those 90 days once and keeps
  them, newest first, until it records another or its clock goes back; each
  contacts and directory read only picks from them, so its work does not grow
  with every departure it ever recorded.
- An app takes a departure only for an address it has a conversation or a pin
  for, checks the signature against the pinned organization key, adds a notice
  to the conversation if there is one, keeps it readable (the pinned device
  stays, so earlier messages still open) and refuses to send. The person is no
  longer offered as a contact, even by a server that still lists them. A
  device of theirs the app had not seen, which their organization certified
  before they left, is taken for what they sent from it then, within the 31
  days, and told of as any added device is; nothing is sent to it. One
  certified later is refused.
- After the 90 days, and for an app that missed the departure, servers still
  refuse keys, messages and files for that person with 410 and a plain answer:
  their own server says who left and when; a sending server says only that the
  person is no longer at that partner, never the partner's own words. A partner
  answers 410 only to partners in the departure, and 404 to anyone else, as for
  someone it never had. A partner's file endpoint answers before it checks the
  signature, so it says nothing of departures; the sending server refuses a
  file itself when the partner's last directory carried the departure.

## Retention

An admin makes two choices on the Server page, both off until chosen. They
are kept in the database and apply only to the organization's own apps; a
partner's people keep their copies as their own organization chooses.

- How long apps keep messages: no limit, a year, 180, 90, 30 or 7 days. The
  server gives the choice to its apps with their contacts, and tells them to
  read their contacts again at once. An app takes only one of those values
  and ignores anything else. It deletes a message once it is older than that,
  counted from when it reached this computer, or was written on it, so a
  sender's clock cannot keep it longer. A conversation left empty goes with
  it, and so does a message still waiting to go out, since that is the same
  text. An app does this as it starts, every ten minutes and when the choice
  changes, even while it cannot reach its server and after it was removed,
  and says the time in every conversation.
  A received file goes with its message: the message holds the only key to it.
  A sent file's kept copy is deleted with its message.
- Whether a removed person's app deletes what it holds. If so, the 410 that
  tells their app it was removed, which the server gives only once the app
  proves its key, also says to delete. The app keeps only who it was, to say
  what happened: its conversations, contacts, pins, outbox, private keys
  and copies of sent files are gone. An app that never connects again keeps what it had; the Server
  page says so. The choice is kept with each departure when the person is
  removed, so a later choice neither spares nor reaches anyone removed
  before.

A clock that is wrong, or jumps, deletes nothing before its time while the app
hears its server. An app deletes by age only when two clocks say so: its
computer's, and its server's, which every answer carries in its `Date`. What a
message's age counts from is taken from the later of the two. So a computer
that was behind loses nothing once it is set right, and a server whose clock
is wrong deletes nothing at its apps. While an app hears no server, as one
that was removed, it carries the server's time on by its own clock: what it
sees pass counts as it passes, and a longer stretch, when it was closed or the
clock jumped, counts as one day at once and in full after thirty more days it
has seen. So it then deletes somewhat late. It deletes early in one case: a
clock far ahead also makes every certificate look expired, so the app hears no
server, and if it stays so through thirty days of use, what the clock jumped
over counts, and messages go by it. Nothing on the computer tells that from an
app that was closed for as long; until then, setting the clock right loses
nothing, and the app says why its server cannot be reached. A time later than
both clocks, written while one of them was ahead, is taken back to now, so
nothing stays for it. A message that waits for its sender to be checked goes
by the same two clocks. What a removed app hides for some days (see A person's
devices) is the exception: it goes once either clock says the days are over,
since deleting it is what the organization chose. Nothing else follows the
server's clock: when a message says it was written, and how long keys are
kept, go by the computer's own, or a server could date what people write and
keep old keys alive. So the window says when the computer's clock and its
server's, as the last answer gave it, are five minutes or more apart, as
Kerberos allows: how far, which way, and that the times on messages, here and
on those the person sends, follow the computer's clock. Days the app was
closed, or the computer slept, with no server to hear since, do not make a
right clock wrong: for this alone they count in full at once, unless the clock
moved ahead by more than the time that passed while the app ran, as a counter
no one sets tells.

Making the time shorter asks first, since it cannot be undone. Choosing either
is recorded in the event log. The server's own times are fixed and the Server
page shows them: messages and files no one collected are dropped after 30
days, including the time a message waited for a partner that could not be
reached, and handled reports after 90 days, both by the sweep the server runs
every ten minutes; the newest seven daily copies of the database are kept,
for seven days at most, and departures are kept for good.

Deleting is housekeeping, not a guarantee: whoever saw a message could have
copied it, and a saved file stays where it was saved.

## Messages

- Sessions use libsignal unchanged: PQXDH for the first message (X25519 with
  Kyber-1024, which NIST made ML-KEM-1024 with small changes) and the Double
  Ratchet with its post-quantum extension after. Mohur adds no cryptography
  of its own.
- Every week the app makes a new signed prekey and a new post-quantum
  prekey under one id, both signed with its identity key, and gives them to
  its server. Only once the server takes the pair does the app count the old
  one as replaced; a pair the server did not take is offered again, never
  made anew. A replaced pair stays 63 days, then it and the record of its
  post-quantum uses are deleted: a sender gives up a session nobody answered
  after 30 days, libsignal's limit, and starts again from the current pair,
  and a message waits on servers 30 days in all.
- An app asks its server for the keys of only the devices it has no
  session with, at most five, and its server passes those names on to a
  partner; an app is never given, and never spends, its own. Each device
  given gives up one of its one-time prekeys, within budgets of an hour: 10
  for one person asking for another, 60 for a partner asking for one of our
  people, and 100 for one person from everyone together. A request past its
  own budget takes nothing of the person's, and a person who is not here
  counts toward nothing. Past a budget the keys still come, without one-time
  prekeys, and the session starts from the signed pair alone, so nobody who
  may write to a person can keep their one-time prekeys used up, or make
  their apps make more without end, and no message waits. The budgets live
  in memory, in a table bounded as the per-source limits are; when it is
  full, keys go without one-time prekeys and the journal says so.
- A device whose keys do not check out, or that its server hands out no
  keys for, is asked for again after a minute, then twice as long each
  time, at most an hour, while the app runs. A post-quantum key that holds
  a number out of range is such a key too, even when its device signed it:
  libsignal refuses it, as section 7.2 of FIPS 203 asks.
- The app tops up its one-time prekeys, 100 at a time, when its server holds
  fewer than 20, and its server tells it which it holds. One no longer held
  was handed out: the app keeps its private half 63 days from when it first
  saw it gone, as a replaced pair is kept, and of those only the 1,000
  handed out last, so whoever drains a person's keys does not grow their
  vault. A batch the server refused is offered again, and no other is made
  meanwhile; one whose upload got no answer may have been taken and handed
  out, so it is never offered again. Ids go round within 1 to 2^24, past
  those in use. A failed top-up still lets the weekly pair be replaced, and
  mail come and go.
- The app encrypts for each recipient device and sends the result to its own
  server. A server forwards to the partner's server with a request signed by
  its organization key. The partner's server checks the signature against the
  pinned key before it reads the body, then the connection, the sender's
  domain and the recipient.
- A file goes to a partner once, however many of the recipient's devices the
  message is for. The server asks before it sends one (`Expect`), so a
  partner that has the file already, or has no room for it, says so before
  any of it goes. A message the partner refuses as malformed or too large is
  shown as not sent; it would be refused again.
- When the partner's server cannot be reached, is busy, cannot store it now
  or does not take the signature, the sender's server keeps the ciphertext
  and tells the app it was sent. It tries again after 30 seconds, then after
  twice as long each time, at most every ten minutes, up to 32 envelopes a
  request; later mail goes behind it. What one device wrote to another
  arrives in the order it was sent. Each partner's waiting mail is sent on
  its own, so one that is slow, or keeps getting new mail, holds up no
  other. Mail goes only while its sender is still chosen for that partner,
  read again before each request. Mail the partner refuses, or whose file is
  gone, is dropped and holds up nothing behind it; when the partner refuses
  a request, each envelope in it is tried alone, so only the one it refuses
  is dropped. A held file stays until the last waiting envelope that names
  it has gone.
- A file that waits holds up only its own conversation: the messages that
  one device wrote to the other after it. They stay behind it, as a message
  that comes after six later exchanges, or 2,000 later messages, no longer
  opens (libsignal). Waiting mail that follows no file goes first. Then the
  files go, one message at a time, and once the partner asks for one, new
  mail that follows none of them goes at once. When the partner answers that
  it cannot take a file now, as it has no room or fails to store it, that
  conversation is tried again later and the others go on. A file goes for as
  long as it moves, so any number of them gets through a slow line; one that
  stood still for a minute, or took 55, which is more than a partner allows
  for the largest, is given up for now, and no other file is tried until the
  next time. While a partner runs an older Mohur, a held file goes only
  once a small signed request shows it updated, as an older Mohur takes a
  whole file before it refuses it. A paused connection keeps its mail, and
  removing the partner drops it and its wait. At most 5,000 messages wait
  for one partner; beyond that the app keeps the message itself.
- A message that cannot go waits in the app's outbox while its own server
  cannot be reached or cannot take it, and also when it is the first to
  someone whose organization's server cannot give their keys now, because it
  cannot be reached, is busy or runs another Mohur: the sender's server
  answers 503 for those keys, as for mail. Keys for someone the partner's
  admin has not chosen, or who is not there, are refused with the words a
  message to them gets. The app encrypts it again at
  each try, and libsignal opens a message at most 25,000 steps ahead in its
  chain, so tries come 5 seconds after one that failed, then twice as long
  each time, at most ten minutes apart, also while the app waits for mail; a
  new message that cannot go begins at 5 seconds again. None is made while
  the server cannot be reached, and the outbox goes at once when it answers
  again, or when a message goes to the same person or the same partner. What
  goes to anyone else leaves the wait as it is, and so does a receipt that
  cannot go. A message that waits keeps later ones for the same person behind
  it, in order, also one written since, which goes only once the older ones
  went, but holds up no one else's: one for a person with no device whose keys
  check out now, or who is not on the list now, waits for that person alone,
  and one refused for any other reason (a partner no longer trusted or no
  longer connected, a refusal from the server) is shown as not sent, with the
  reason under it, while the rest go on. A receipt waits behind no message.
  Nothing is refused while the app's own server cannot be reached or takes
  this app no more for now (too old, not known, removed): everything waits.
  The outbox has no end of its own: a message there shows as waiting to send
  until it goes, or until the person's own choice of how long messages are
  kept takes it. Why messages to someone wait is said under the newest of
  them, where the server says it (`waits` in its refusal) or the app knows
  it; it is not saved. Mail a server holds for a partner, by contrast, is
  shown as sent and is deleted after 30 days if the partner has not taken it;
  the Partners page says since when it waits, and when it is only files.
- A message is shown in its conversation and saved, with its place in the
  outbox, the moment the person sends it, and a file once it is uploaded. The
  app does one step at a time with its server, and one can take half a minute
  when the network stalls: only the message's first try waits for that, so
  nothing typed is lost if the window is closed meanwhile. One the computer
  cannot save, as with a full disk, is not sent and comes back to where it was
  typed, and the window says why.
- A message, and each receipt, goes into the outbox, saved, before its first
  try, and leaves it once sent, so a try the app quits during goes at the
  next start; as it quits, the app waits up to three seconds for what it is
  sending and for the step of its round in hand, and for what was just typed
  until it is saved, ends the wait for new mail at once, and begins nothing
  more, so a stopped app asks its server nothing after it stopped. A message from an older app that was still being sent is shown
  as not sent. Each item leaves the outbox as it is at that moment, so
  reading the contacts again during a pass, which may take out messages to
  someone who left or older than the organization keeps, sends nothing twice
  and nothing taken out. Receipts go into the outbox in the same save as the
  messages they answer, before the batch is acknowledged, so a connection
  lost at the acknowledgement loses none; the batch that comes again is all
  duplicates, which get none. The keys a message moves on as it opens, what it
  says and its receipt reach the disk together: a save in between, as of a
  message being typed, waits for all three. A message opens only once, so a
  stop after a save that held the keys alone would lose it.
- The recipient's app decrypts, then returns an encrypted delivery receipt the
  same way. When the person sees the conversation in a window that has focus,
  their app returns a read receipt for the messages that arrived since they
  last looked; never to someone they blocked or who left, and not from an app
  its organization removed. Both name messages by id, at most 500 to a
  receipt, and carry the time on the recipient's side.
- The sender's app believes that time only between when it sent the message
  and when the receipt arrived, so a wrong clock or a false time stays within
  what it saw itself. Read is never earlier than delivered, the first time
  given stays, and no receipt moves a message back. A message shown as not
  sent takes a receipt too: the answer to its sending can be lost on the way
  back after the message went, and the receipt shows it arrived. One a receipt
  showed arrived is not shown as not sent later, when the server refuses a
  second try. Apps from before read receipts send delivery receipts with no
  time, which counts as the moment they arrive, and ignore read receipts.
- When a message was written is its sender's word, and is believed only from
  the first day of 2026, before which there was no Mohur, to the moment the
  message came: an earlier time is taken as that day, a later one, or none,
  as that moment. So neither a wrong clock nor a made-up time keeps a
  conversation at the top of the list.
- What a message holds is kept only when it reads as a message: an id of
  the app's own form, at most 64 characters, and a file whose blob, key, iv,
  hash and size read as a file's. Text keeps no control characters but tab
  and line ends, and no lone surrogates, so a message takes in the vault no
  more than twice what it says. A message that does not read is dropped with
  a line, and the log says only that: nothing it holds is logged.
- A conversation holds one line a day, by UTC, for each reason messages in it
  were dropped, which says how many: "7 messages could not be opened today and
  were dropped." It moves to the end each time. Such lines appear in at most
  200 conversations a day with one organization's people; past that only the
  log says it. So messages that do not open fill no vault, however many come.
- A sender the app does not know, with no pin, no conversation and no place
  in the list, is kept only once something they sent is. Otherwise the pin
  and the session their message made go and no line is left, or a partner's
  server could make up senders without end, each staying for good.
- What comes is kept within bounds, so no sender, partner or server can fill
  a computer or freeze the app. Each day, by UTC, the app keeps at most 1,000
  messages or 4 MiB from one sender, and 5,000 or 16 MiB from one
  organization, far more than people write; the rest are opened, so the keys
  stay in step, and not kept, with one line a day in the conversation, and
  get no receipt. All messages kept take at most 256 MiB, years of heavy use,
  counted generously; past that nothing more that comes is kept, a line says
  so once a day in each conversation, and a bar says so until there is room.
  The day's counts live in memory: a restart begins the day again, and the
  256 MiB hold all the same. The window is given the conversation it has open
  alone, its newest 300 messages, and 300 more each time the person asks for
  earlier ones, not every conversation each time something changes.
- Every wait in the app, such as the minute between two reads of the contacts
  or the one before a message is tried again, is measured by a counter no one
  sets, so a clock put back keeps nothing waiting.
- Servers drop ciphertext that nobody fetched 30 days after the sender's
  server took it, counting the time it waited there. The partner keeps such
  mail only for what is left; the sending server says when it took it, and a
  time ahead of the partner's clock gives no extra days. A message that
  names a file waits no longer than the file, which a server keeps at most
  30 days from when it came, so neither outlives the other.
- A file is written under a name of its own until it is whole, and takes
  its real name in the same change that records it, so two tries of one
  file, or one cut off when the server stopped, never stand in each other's
  way. Files no record names, such as one cut off, are removed as the
  server starts, and while it runs once they are an hour old, or a day for
  one still being received. A full disk is told apart from a sender that
  stopped: the app hears that its server cannot store files now, and a
  partner that it may try again.
- The files waiting on a server are bounded, so no one person and no one
  partner can fill its disk: one sender may have 5 GB waiting there, all of
  one partner's people together 20 GB, and each file must leave 2 GB free
  on the disk, so mail, backups and updates go on when files cannot. A file
  counts from its upload until it goes, and is held to the bounds by the
  size it declares, before a byte of it is read; no more than that is read,
  and one that declares none counts as 100 MB. Files still coming in hold
  their room, so two uploads that begin together cannot both take the last
  of a bound. One of our people past their bound is told why and how much
  may wait; a partner is answered so that it keeps that message and tries
  again, and the admin's log says which partner, at most once a minute and
  only once its signature checked, never which person. The room on the
  disk is read on Linux. A file for, or from, someone here who left while
  it came is refused in the same change that would record it, so nothing
  of theirs stays. A received file stays its 30 days even once it was
  fetched: the app fetches it from its server each time it is opened.

## Files

- The app encrypts each file with a fresh random 256-bit key, AES-256-GCM, a
  single pass, up to 100 MB.
- The encrypted file goes to the sender's server and on to the recipient's
  server. The key, the file name, its type and the SHA-256 of the ciphertext
  travel inside the encrypted message.
- The recipient's app checks the hash and the GCM tag before it offers to save.
- A file goes up, and comes down, outside the app's serial queue, which
  holds the message keys, so mail comes and goes while a large file moves on
  a slow line. Its message is stored and sent only once it is up, after the
  app checks again that the person can still be written to and that it did
  not set its conversations aside meanwhile. A file whose message went while
  it came down, as the organization's time ran out or the app set its
  conversations aside, is not given.
- Sending takes two steps. The main process reads the picked file once, holds
  its bytes with a one-use token for that conversation, and sends them only
  when the person presses Send; the window gets the token, the name and the
  size, and can name no file on disk. Switching conversations or Cancel drops
  it. Empty files go like any other.
- The sender's app keeps the encrypted file it sent in a `sent` folder beside
  its vault, named by the message's id, so the sender can save it again from
  the conversation. Only the vault holds its key, and the copy is checked by
  hash and GCM tag like a received file. A copy can be saved for 30 days, as
  long as the recipient's server keeps the file, and is deleted with its
  message, after those 30 days, or when a removed app erases. The sender's
  other devices fetch it from their own server, which keeps it for them as
  long. The app sweeps
  the folder as it starts, every ten minutes and when its organization's time
  for messages gets shorter, and deletes anything in it that is not a copy it
  still offers.
- File names are shown and saved without control, direction and other
  characters that show as nothing, with each run of blanks as one space,
  without the characters Windows reserves, and with Windows' device names,
  `desktop.ini` and trailing dots made harmless. So "invoice[RLO]fdp.exe"
  cannot read as a PDF, and "invoice.pdf", sixty blanks and ".exe" cannot
  hide its end. A name longer than the 255 UTF-16 units Windows takes is cut
  before its extension, where it is sent, where it comes in and where it is
  saved; the path offered for saving stays under 260, as most programs open
  no longer one.
- A file from someone else whose kind can run a program or change the computer
  when it is opened says so: programs and installers, scripts, settings and
  shortcuts, remote desktop files, disk images. The list is in
  `client/src/core/files.mjs`.
- Windows acts on some kinds before anyone opens them, or never shows their
  extension: a shortcut's icon is fetched from wherever the file says as soon
  as its folder is shown, which can hand the person's Windows sign-in to a
  stranger's server, and "invoice.pdf.pif" shows as "invoice.pdf". Such a file
  is offered with `.download` at the end of its name, as browsers do. The
  name it is saved under decides: one too long is cut, and if the cut leaves a
  name Windows acts on, or a program where the name sent was none, that one
  gets `.download` too.
- Every file saved is marked as coming from the internet, with a
  `Zone.Identifier` stream, so SmartScreen asks before running it and Office
  opens it closed to changes, its macros blocked. One's own sent files too: a
  file downloaded, sent and saved again must not lose its mark. The mark names
  no address, as Windows can ask Microsoft about one, which would tell who
  writes to whom. A drive that takes no mark, such as a FAT stick, gets the
  file without one, and the window says so.
- A file is saved under a passing name beside the target, marked first, then
  written, then renamed: it never stands under its name unmarked or in part,
  and a file it was to replace stays when saving fails. The folder is opened
  afterwards, but not for a file that can run.
- The window draws each file's kind from its name's extension only. It does
  not ask Windows for the file's icon, which would load whatever icon handler
  another program installed for an extension a stranger chose.

## Signatures

Every signed value is the Ed25519 signature of a context label followed by the
fields, each written as a 4-byte big-endian length and its bytes. Go and the app
build the same bytes; there is no JSON canonicalization.

| Context | Fields | Signed by |
|---|---|---|
| `mohur/org/v1` | domain, name, server, key | organization key |
| `mohur/device/v1` | address, name, device id, identity key, auth key, issued | organization key |
| `mohur/fed/v2` | method, path, from, to, time, nonce, SHA-256 of body | organization key |
| `mohur/session/v1` | domain, address, device id, nonce | device auth key |
| `mohur/left/v1` | address, name, day left (Unix seconds) | organization key |
| `mohur/link/v1` | link id, address, new device's name, identity key, auth key | approving device's auth key |
| `mohur/remove/v1` | address, number of the device that removes, number of the device removed | the removing device's auth key |

An app signs in by signing a challenge that keeps nothing on the server: its
expiry, random bytes, and an HMAC over them, the person and the device, with
a key the server makes when it starts. A challenge signs in once, within a
minute; the ones that did are kept for two minutes, so the server holds
only real sign-ins.

Federation requests older than five minutes, or with a nonce already seen, are
refused; a nonce counts as seen once it is written, and one this server
could not write is refused.

A federation request names the SHA-256 of its body in `Mohur-Body`, the hash
its signature covers. The receiver checks the signature, and keeps the nonce,
before it reads a byte of the body, and takes the body only if it is the one
named; a file is recorded only then. Until the signature checks, every refusal
is the same 403 `Refused.`, whether a connection exists and whoever a file is
for, so a stranger learns nothing of an organization's partners or of who is
chosen for them; only a signed request hears that a person is not chosen, that
there is no room for a file or that the connection ended. Each path takes only
the body it needs: none for a read, 64 bytes for a notice, 12 MiB for a
delivery and one file. Releases before 0.3.0 send no `Mohur-Body`, which they
ignore when they receive it, and still work: their body is read first and
whole, before anything that depends on a connection, on a person or on what
waits here is told, a file is recorded only once its signature checked, and a
delivery or a file from them is read one at a time for each partner it claims
to be and two at a time in all. Another waits with 503, which they try again
on, so whoever claims to be a partner holds at most 24 MiB of bodies in memory
and 200 MB of disk.

A list that an app or a partner sends, in a request or an answer, is read
one entry at a time and refused once it holds more than any Mohur sends: 32
envelopes, four files to an envelope, five devices to a person, five key
bundles, and 10,000 people and 1,000 who left in a partner's directory. A
long list of tiny entries such as `[0,0,...]` never becomes that many
entries in memory. A partner's answer is read up to 32 MiB for its
directory and 64 KiB for anything else.

Servers from before several devices per person signed under
`mohur/fed/v1`. Such a request is answered with 503 and words that ask its
admin to update, so that server keeps its mail and tries again (0.1.6 does;
earlier ones leave it to their apps, which encrypt it again at each try, so
conversations their people already have stop working after about a week).
That server writes the words in its journal only: its admin sees nothing on
their own pages.

Every federation answer carries `Mohur-Fed: 2`, the signing this version
uses, and `Mohur-Fed-Min: 2`, the oldest it takes, so a later release can say
that it no longer takes this one's requests. A server reads a partner's
version only from an answer that is certain: one with `Mohur-Fed` comes from
this version or a later one, and a later one whose `Mohur-Fed-Min` is above
its own means this server must update; a 403 without `Mohur-Fed`, as JSON
saying exactly `Refused.`, is how every release before 0.2.0 refuses a
signature it cannot check, so that partner must update. Any other answer,
such as a firewall's or a proxy's page, says nothing of the version: the mail
waits as for a partner that cannot be reached, and the mark stays as the last
certain answer left it. The mark is kept with the connection, so it survives
a restart; a new key starts without one. A request signed under
`mohur/fed/v1` with the partner's key, and a new nonce, sets it too, and one
signed as this version signs takes it away. A request to connect signed under
`mohur/fed/v1`, with the key the asker's domain shows, is kept: the Partners
page shows it with the mark, and the admin can accept it now.

The Partners page marks a partner that must update **Must update** and one
that no longer takes this server's requests **Update this server**, lists
them right after partners whose key changed, and says what it means: messages
between the two organizations' people wait, at most 30 days, and on Mohur
0.1.5 or older the conversations its people already have stop working after
about a week. For an older partner it gives the words to send its admin, with
a Copy button: the same words its server wrote in its journal. A partner whose
mail has waited here ten minutes shows since when, and the day the first of
it is deleted unless the partner takes it, and says so when only files wait
while other mail goes; after a day it is listed with the partners that need
the admin, whatever the cause.

A request whose time is more than five minutes from the receiver's is
refused with words that say the clocks differ, and every federation answer
carries `Mohur-Time`, the receiver's Unix time as the request came. Times are
Unix seconds, so time zones never count; only a clock that is wrong does,
such as a virtual machine that slept or a server without time
synchronisation. The sender compares that time with the one it signed: a
partner a minute or more off is shown on the Partners page, with how far and
which way, and logged once; past five minutes it is marked **Clock differs**,
as the two servers then refuse each other's requests and mail waits, at most
30 days. The page compares this server's time with the admin's computer to
say which clock is likely wrong. The app hears why a first message waits.
The difference is kept in memory and learned again from the next answer,
which comes at the latest when an app reads its contacts. A partner's own
requests that are too far out mark nothing: they are refused before any key
is checked, so anyone could send them.

A request from a domain with no connection is checked against the key kept
when its connection ended here. Signed with it, and with a new nonce, it is
answered 403 with `Mohur-Connection: none`: an older server takes the 403 as
before, and this version ends its side of the connection, but only while it
is still the connection the request went for. Without that key the answer is
the 403 anyone unknown gets, after the same checks as for a partner, so no
one else learns whom this server was connected with. 410 is not used for it:
deliver and keys answer 410 when a person left.

## Deleting a message

A person can delete a message or a file from all of their own computers, any
one and at any time: **Delete for me**. The other person keeps theirs and is
not told. Deleting for both sides is planned, and not built yet:
[design/deleting.md](design/deleting.md) says how it is to work.

- The message goes from this computer at once, also while it is offline, and
  takes its key with it, if it is a file, and the kept copy of a file this
  app sent. A conversation left empty goes too. No line stays.
- The person's other devices hear of it in a message encrypted for them, as of
  a block, which waits in the outbox until it can go. It names the other
  person, whose message it was, and its id. Servers see only that something
  passed between one person's devices.
- A message that waits to be sent goes no more. One that is on its way at that
  moment may still arrive. The question says so before.
- It does not come back. A sender that got no answer sends a message again,
  and a device may hear of the deleting before it gets the message. So each
  device keeps which messages were deleted: with whom, from which side, the id
  and when, and nothing of what they said. It keeps that for 31 days, as long
  as mail can be on its way, by the same two clocks as the retention, and the
  last 2,000 at most. A message that comes again in that time is dropped in
  silence and gets no receipt.
- Ids are the sender's choice, so the one a person deletes is known by its
  side as well: an id used on both sides of a conversation deletes only the
  one they chose.
- A device the person no longer has, which may be a stolen one, deletes
  nothing, as it unblocks no one. Nor does anyone else: the same message from
  the other person is dropped as one of a kind the app does not know.
- An app its organization removed deletes what it keeps, and tells no other.

One of the person's devices that is off for more than 30 days never hears of
it, since servers keep mail no longer, and one on Mohur 0.4.0 or older does
not know what it is told. Both keep the message. What was saved, copied or
photographed stays where it is, and so may an older copy of the encrypted
vault, such as one Windows made.

In the window a small bin stands beside a message while the pointer is on it
or it has the focus; a right click and the Delete key do the same. The
messages of a conversation are one stop for the Tab key, and the arrow keys,
Home and End move among them. One question follows, with the message it is
about and what stays, and Cancel has the focus.

## Blocking and reports

A person can block someone from the conversation menu. Blocking happens on
the person's own devices:
- Messages from a blocked person are still opened, so the conversation keys
  stay in step, but they are not kept and get no delivery or read receipt.
  One that cannot be opened leaves no line in the conversation, and nothing
  that comes while someone is blocked, such as a line that they added a
  device, moves their conversation up the list.
- What waits to go to them goes no more: receipts are dropped, and messages
  show as not sent, with why. Unblocking sends none of it.
- Neither the blocked person nor any server is told: a block goes to the
  person's other devices encrypted like a message.
- Unblocking picks the conversation up where the keys are.

Each block and unblock carries when it was made, and on every device the
latest change for each person wins, in whatever order the changes arrive. A
change is dated by the earlier of the device's clock and its server's, carried
on in full over days the app was closed, and is always later than the last one
that device knows of, by a millisecond at least. So a device whose clock is
wrong decides nothing for good: the next change made after its own was heard
of comes after it. A change from another device dated more than a day past
both clocks is taken as that day, so no time, a stolen device's neither, keeps
a block for ever. Two changes at the same moment leave the person blocked.
From a device the person no longer has, which may be a stolen one, a block is
taken for the 31 days its messages are, and unblocking is not.

Each device also passes the whole list, with times, to the person's other
devices whenever the set of them changes, and once a week. A computer added
later has it from the one that approved it at once, and one that missed a
change, as after a month switched off, within a week. A device takes from the
list only what is not older than what it holds. An app its organization
removed passes nothing on, and keeps only messages waiting to go out.

A person can also report someone to their own organization's admin. A report
holds:
- who sent it and whom it is about;
- one of four reasons;
- an optional note of up to 1,000 characters in their own words.

A report never holds a message. Messages stay encrypted between the two
people. The note is sealed at rest with the instance key and is never logged.
Partners hear nothing of reports.

A report is about someone who can write with the person: anyone here who
joined, also when they left since, or anyone at a connected partner that the
admin lets this person write with, on the partner's list now or not. A partner
paused by a changed key counts as connected, as its admin has yet to decide.
Any other report is refused, with the reason and the way that is left: to tell
the admin directly.

A note reaches the admin as it was written. Tabs stay, every kind of line end
becomes a new line, and other control characters and those that would show the
text in another order are taken out; no one can see them to remove them, so
they refuse nothing. A note from before that is shown the same way.

An admin sees open reports on the Reports page and marks them handled. The
page says how both people stand now, and offers the People page (remove the
person) or the Partners page (choose who writes with that partner, or
disconnect) while that still helps. A person can send five reports a minute,
from whatever address, and have 20 open; a server keeps at most 1,000 open. Of
each person at most 20 count towards that, so not even a pile from before there
was a limit for each keeps the others out. Three or more open reports of one
person can be marked handled in one press, which the page asks about first:
those it showed, so one that came since stays open. When someone leaves, the
reports they sent stay open and say so: a person who reported harassment and
then left is not to be missed. Handled reports go after 90 days.

A record in the database that no longer reads costs only itself: the others
are listed and counted, new ones are taken, and the page and the log say how
many could not be read. A note that no longer opens costs only the note.

## What the log says

mohurd logs what an admin or an operator must be able to see: sign-ins to
the admin pages, what an admin changed, devices that join or go, partners
that connect, fail or are refused, and limits that were reached. It names
people here by user name. It does not say who writes with whom, so no line
holds a person's address or names a person beside a partner. Requests to a
partner about people carry their addresses, so one that got no answer is
logged with its method, the partner's server and the cause alone, without
anything the partner sent that Go quotes. One that the partner refused is
logged with the status and our own words for it. The partner's words are
kept only between organizations, as they tell an admin what to do. Every
test that runs a server checks what that server logged. The IP address of
someone who connects is logged where an admin sets up the server, signs in
or changes their own sign-in, or someone tries to, and where connections are
turned away.

## Limits per source

Requests anyone can send are limited per minute and per source: an IPv4
address, or an IPv6 /64, which one host can fill with addresses. All the
networks of one /48, the most one customer is commonly given, have four times
as much together. The log keeps the full address. The table of these limits
holds at most 65,536 sources, and a window leaves at the first request a
minute after it started. While the table is full, a new source is refused,
never let through unlimited, and the log says so once a minute.

An office, a hotel or a mobile network is one address, so what others there do
must not keep anyone from Mohur who proves who they are. A request with an
invite, a link code, a setup code or a reset code that this server made, or
from a browser the admin signed in from before, counts for that alone, in a
table of its own, with the same numbers. Only what proves nothing counts for
the address.

App sign-ins are never refused for their number. A challenge keeps nothing and
costs an HMAC. A sign-in costs a record read and one signature check, and up
to 600 a minute from one source, more than an office sends, are checked side
by side. Any more from there are checked one at a time, all sources together,
each waiting at most ten seconds for its turn, so they take little of the
server, and one with a right signature still signs in.

## Connections

A connection must keep moving. The TLS handshake and a request's headers
have 10 seconds. A request's body must then come, and its answer be taken,
at 32 KiB a second on average, after a grace of 30 seconds for the body and
60 for the answer, so a 100 MB file goes over a slow line while a client
that trickles or stops is cut. The answer's clock starts when the body was
last read, and once a request is read in full nothing more is read until it
is answered, so the inbox may wait its 25 seconds. A connection carries 32
HTTP/2 requests at once, and an idle one closes after 2 minutes.

mohurd keeps at most 3,072 connections open, a file each, with as many again
for the files they move, inside the 8,192 files the service may open. While
fewer than half are open, a source (an IPv4 address or an IPv6 /64) may open
512, so an office behind one address works. Once half are open, a source
may open 64, and an IPv6 /48, one site's addresses, 512, so a few hosts
cannot take every connection. A connection past these limits is closed as
it comes, and the log says so once a minute.

The mail that requests hold in memory at the same time is bounded too, so
many large ones cannot use up the 1 GB the service may take. One request
with mail carries at most 12 MiB; the largest there is, 32 envelopes with
256 KiB each, takes 11. What the apps send and fetch may take 48 MiB
together, and one person 12 of them. Partners' deliveries have another
48 MiB, and one partner 12 of them, so no partner holds up the people here.
A request takes its room before any of its body is read, after its session
or signature checks, by the size it says it has, or 12 MiB when it says
none, and gives it back when it is answered or cut off. An answer of the
inbox carries at most 4 MiB, and always at least one envelope; the app asks
again until nothing waits. One person's requests are handled 64 at once,
from all their computers. A request that finds no room waits for it up to 4
seconds, and is then answered 503, which the log says once a minute: the app
keeps the message, says why and tries again, and a partner's server keeps
its mail and does the same. Four people here who together send as slowly as
they may can hold the apps' room for some minutes; the others' mail then
waits in their apps, and nothing is lost. A request takes about six times
its size while it is read, checked and stored, so all of this, with the two
password checks that run at once and the bodies of older senders, stays
inside the 1 GB. Past 768 MiB, unless `GOMEMLIMIT` says otherwise, mohurd
frees memory sooner rather than take more.

mohurd takes TLS 1.3, and TLS 1.2 with the ciphers that encrypt and
authenticate in one step (AES-GCM and ChaCha20-Poly1305) and a new key for
each connection, whether its certificate is automatic or from files.

When mohurd is told to stop, an app waiting for mail is answered at once and
requests under way get 30 seconds; the rest are cut. mohurd then waits for
every request, for the mail, notices and partner reads being sent, for the
daily backup and update check and for certificate renewal, and closes the
database only after all of them. A request that comes in that time gets
503.

An app whose server cannot be reached, or is busy, says "Connecting…" and
asks again every five seconds. Anything else that keeps it from its server
it says, and asks again less and less often, as it does not pass by itself:
a refusal from its server, in the server's words; a key for its organization
other than the one it joined with, when it reads and sends nothing; and a
server certificate that this computer does not trust, or that is not valid on
this computer's date, which it shows with the year, as a wrong clock is the
likely cause. It asks after 15 seconds, then after twice as long each time,
at most five minutes, and at once when its window comes to the front, at most
every ten seconds, as the person may have just set it right. An app its
server is too old for, or does not know, asks every minute. Each round signs
in once: a round that could not sign in asks nothing more.

## What servers learn

Servers see who writes to whom, when, and how large the ciphertext is. They do
not see message text, file contents, file names or keys. A report that a
person sends to their own admin is the one place where their own words, not a
message, reach the server. An organization's
admin can add a device for their own employee; the employee's partners then see
the new-device notice, so it cannot happen silently. When a person leaves,
the partners they could write with learn that, with their name and the day,
signed by the organization key.

## Privacy page, terms and crashes

What each part keeps, Mohur's promises and the terms of use are in
[docs/policies](policies/README.md). The app ships both pages and shows them
itself from the join screen and the empty conversation view, so it holds no
address of denyfirst's and never connects anywhere to show them. Joining
accepts the terms.

The app starts Electron's crash reporter with uploading off. A crash dump can
hold parts of open messages; it stays on the computer, and is deleted right
after a crash of the window or of a helper process, and at the next start
after a crash of the app itself.

The reporter catches a crash before Windows Error Reporting can, but not every
kind: a fast fail, as after a stack buffer overrun, ends the process at once
and skips every handler in it, so Windows writes its own report, which the
person's Windows settings may send to Microsoft. Two ways to keep Windows
out do not work for a Store package, and the privacy page promises neither:

- Electron's `ignoreSystemCrashHandler` does nothing on Windows.
- Electron's helper for such crashes, `Mohur_wer.dll`, and Windows' list of
  programs to leave out are both named in the person's registry. A package
  writes there into a private copy that Windows' reporting never reads.

The window's page runs in a process of its own. When that ends without the
app, on a very long conversation out of memory say, the app opens the page
again, and a bar says that what was typed and not sent is gone. The engine
runs on meanwhile. After three times in ten minutes the app asks instead
whether to open it again or quit.

What is typed stays with the person it is typed for. Another conversation
opens with its own text or an empty box, so nothing meant for one person is
one Enter away from another, and a text that could not be sent comes back to
the conversation it was typed in, whichever is open by then. The window keeps
this in memory alone, and drops it when the app is removed or joins again. Why
something was not sent, or a file not saved, is said where it belongs and
stays there: under the message or the file, or above the message box when no
message was left (`client/src/renderer/drafts.mjs`).

## What the installed app takes from outside

Electron, Node, Chromium and libsignal take many settings from the environment
and the command line, for people who build software with them. In an installed
app each is a way to run other code as Mohur, to read its window or to make it
trust another server, so the installed app takes none of them:

- **The program itself** (`electronFuses` in
  `packaging/windows/electron-builder.yml`). `Mohur.exe` does not run as plain
  Node and takes no `NODE_OPTIONS`, `NODE_EXTRA_CA_CERTS` or `--inspect`. It
  runs `app.asar` and nothing in its place, and every file in there must have
  the hash that `Mohur.exe` holds. libsignal's library is the one file outside:
  Windows loads it from the disk, where the Store's signature protects it.
- **The environment** (`client/src/installed.mjs`). Before anything else of the
  app is run, the settings of Node, Electron, npm, libsignal and its loader are
  taken out. One of them named a folder to load another libsignal from. A test
  reads the shipped libraries, and fails when one of them reads a new setting.
- **The command line.** A profile's name is all it may hold. With anything
  else, such as `--remote-debugging-port`, which gives every program on the
  computer the open conversations, the app says so and ends.
- **Certificates.** The app trusts the authorities that come with it and those
  that Windows trusts, which is where a company adds its own. It checks every
  certificate, whatever `NODE_TLS_REJECT_UNAUTHORIZED` says. The lab's DNS
  server and authority work only when the app runs from its source.
- **The window.** Its page has an address of the app's own, `mohur://app/`,
  which holds the page's files and nothing else. As a `file:` page it could
  have named any file on the computer or on a Windows share.

This keeps Mohur from being used by a setting. It does not protect a person
from a program that already runs as that person: Windows lets it read what
they can read. One setting of Node's stays, for the same reason: a program that
sets `NODE_COMPILE_CACHE` and prepares the folder it names has its compiled
code run in place of the app's, before the app's first line could refuse it.

## Updates

denyfirst signs each release's `SHA256SUMS` with its release key, as
`ssh-keygen -Y sign` does; the key is in `.allowed_signers` and compiled
into `mohurd`. `internal/sshsig` reads the signature format strictly and
verifies with `crypto/ed25519`.

`scripts/release-build.ps1` builds a release and sets every Go setting that
can change the bytes itself: the Go that `go.mod` names, no cgo, no paths, no
build id, no `go.work` from a folder above, only the modules `go.sum` names,
and none of the machine's own Go settings. A build of the tag on any
machine therefore gives the same files. CI builds a release on Linux and on
Windows on every change, also with other settings in the way, and requires the
same bytes. It builds only from a clean commit: a file nobody committed stops
it, one that git was told to ignore included, and so does a changed file that
git was told to say nothing of. The scripts ask with a list of files made anew
from the commit, because git's own list can carry such marks.

Two parties make each release, as in Porch, so neither alone can.
`build-release.yml` builds the signed tag on a GitHub runner, in a public log.
On the maintainer's machine, which holds the key, `scripts/release.ps1` takes
that draft only if it holds exactly the release's files with their listed
hashes. It rebuilds the tag there and signs `SHA256SUMS` only when the bytes
are the same. `BUILD`, on the same list, says how the draft was built: the
tag, the commit, the Go and the hash of the build script, which have to be
those of the rebuild, and the runner's own Go folder, kind and run, which
nothing else can check. The draft is published only while it holds exactly
what was checked and signed. When the release is published, the Reproduce
workflow builds its tag once more and runs `scripts/release-verify.sh`, which
checks denyfirst's signature, that the release holds exactly the listed files,
that they are the bytes the tag builds, and `BUILD` as `release.ps1` does. The
tag and `main` have to trust the same release key for the same purpose. The
steps are in `docs/RELEASING.md`.

A tag is a release only when a maintainer made it. `scripts/signed.ps1` takes
an annotated tag, signed under its own name by a key in `main`'s
`.github/commit-signers`, on a commit of `main`. Both workflows run `main`'s
copy of it, in a job without a token, before anything of the tag runs;
`release.ps1` runs the tag's copy, in a checkout with nothing changed, added
or hidden from git, and takes only the keys and the history from `main`.
`build.ps1` runs the copy of the folder it is started in, which has to be as
it was committed there. The same script checks in CI that a pull request's
commits are signed by a key its base branch trusts. A pull request can change
that check, as it can all of CI, but only where its review sees it. On a
pushed tag GitHub runs the tag's own workflow, so these checks catch a
maintainer's mistakes; that nobody else pushes a release tag is a setting of
the repository, listed with the others at the end of `docs/RELEASING.md`.

`build-release.yml` is four jobs, each with no more rights than it needs. One
checks the tag. One reads GitHub (`scripts/release-ready.ps1`): CI passed on
`main` for exactly this commit, and for a pushed tag no pull request of this
repository waits; those from forks stop nothing, as anyone can open them. One
runs the tests and `govulncheck`. Only then does the fourth, the only one that
can write, build and leave a draft; it runs no test, no tool and nothing it
compiled. No job can sign. CI on `main` is never cancelled by a later merge.

A release keeps the modules, the Go and the Electron it was built with, and
what is wrong with them may be published long after. `security-watch.yml`
therefore reads `main` and the newest release for known vulnerabilities every
night (`scripts/vulnerabilities.sh`). It can only read, and a look that did
not work counts as a find. A red run tells the maintainers; it tells no
server and no admin. How it tells them: nobody waits for what runs on `main`
by itself, so `main-checks.yml` reads, each time such a run ends, the newest
answer of every job of CI, CodeQL and the scheduled workflows, and keeps one
issue open while one is not green (`scripts/main-checks.sh`). The token that
writes it is beside `main`'s own two scripts and nothing else. The statement
that makes a release's tag asks the same script about the commit to be tagged,
and the one that pushes the tag asks again: without `green` there is neither.
Security watch knows only published faults, so `pinned-versions.yml`
says once a week, in one issue, which pinned versions have a newer one
(`scripts/pins.mjs`). What a registry answers reaches that issue only when it
has the form of a version, and the token that writes it is not there while the
registries are asked.

The release also holds `install.sh`, on the same signed list. The lines in
`docs/INSTALL.md` download it with the program for the server's processor,
check the signature with the key written into them, check that the list names
each of the two exactly once, as a whole line compared as text, and check both
files' hashes before `install.sh` runs as root. If any check fails they remove
the download, so nothing is installed.
`install.sh` refuses a program built for another processor.

The admin's Server page shows the running version. The server asks GitHub for
the latest release list only when an admin presses **Check now**, or once a
day, at a random hour, after an admin turns that on; it is off by default. A
check reaches only public addresses on port 443 and follows redirects only
within GitHub, carries nothing about the organization, and believes a list
only when the signature verifies. A newer version is shown on every admin
page and installed by nothing but the operator's `sudo mohurd upgrade`.

A signature says who made a release, not that it is the newest: every list
ever signed verifies for ever, and whoever controls the GitHub account can
name any of them as the latest. So the newest release that a verified list
named is kept, under `newest-release` in `meta`, and never goes down. It is
kept with the key that verified the list: a server whose release carries
another key forgets it, since whoever holds a stolen key can name a release
that never was. When GitHub names an older one, the Server page says so in red
and in the log, the newer one stays announced, and `mohurd upgrade` on a
server that runs a newer one ends with an error. A server that never saw the
newer release cannot notice; the install lines in `docs/INSTALL.md` name the
release they install. The release key signs denyfirst's other products as
well; a list that names no `mohurd` for Linux is no release of Mohur, whatever
its signature.

A signature also says what it is for. Up to v0.3.0 every denyfirst product
signed its list for the same purpose, `file`, and servers up to v0.2.0 take
nothing else. After v0.3.0 Mohur's are signed for
`mohur-release@denyfirst.dev`, which no other product's check takes and no
other product's list carries. A server from v0.3.0 on reads each list only
when it is signed for what its version is signed for (`updates.Namespace`), so
a list signed for `file` never makes a release after v0.3.0. A server older
than v0.3.0 cannot check the releases after it: it says that the list does not
verify, and is upgraded by hand with `install.sh`, straight to the latest.
`release.ps1` signs for Mohur's own purpose alone and no number up to v0.3.0,
and a test holds every place that names the purpose equal.

The upgrade installs the latest release, straight from any older one, and only
when it is newer and its hash is on the verified list; it renames it into
place and restarts every running `mohurd` unit. It asks GitHub up to three
times for the list and for the program, only when GitHub could not be reached:
what does not verify ends it at once. A check asks once. Both look GitHub's
names up as whole names, never below the server's own domain, and say when it
is the server's name server that gave nothing. Nothing older is kept or put
back: when a unit does not come up, it says so, with the `journalctl` line
that shows why. The desktop app is updated by the Microsoft Store and has no
update code.

Mohur never goes back to an older release, which lacks the newer one's fixes
and may misread what it wrote. The database keeps the newest release that
opened it, under `release` in `meta`, and an older release refuses it when it
opens, before anything is written (`store.OpenRelease`). `restore` refuses a
copy of data a newer release opened, and refuses to replace a database a
newer release opened; what it puts back keeps the newest of the three.
`install.sh` refuses a release older than the one installed, and a program that
does not run on this server, before it changes anything; it restarts every
running `mohurd` unit, as the upgrade does. Releases are compared by number; a development build is
no release, so it neither checks nor moves the newest on. Since an upgrade
goes straight to the latest release, every release opens what any older one
wrote: a change to what is stored migrates at open from every older shape.
Releases up to v0.2.0 do not check, and their `mohurd upgrade` still puts
the program it replaced back when a unit does not come up.

The app gives its version, such as `0.1.0`, in a `Mohur-App` header when it
joins and each time it signs in, and only to its own server. The server
records it with the device once the device has proved its key, together with
the day of the sign-in: the date in UTC, not the time, so a device costs at
most one write a day. It shows both to admins on the People page, and never
puts either in what colleagues or partners receive. A server works with apps from `OldestApp` on
(`internal/server/apps.go`); an older app, or one that gives no version, is
answered `426` with a request to update, which the app shows until it is new
enough. The version is what the app says about itself: it decides whom to ask
to update, never whom to trust.

One answer comes before that one. An app whose device was removed, or whose
person left, and that proves the key it had, hears the 410 whatever its
version: a lost computer, or that of someone who left, may never update, and
it deletes what it holds only once it is told. Apps before 0.1.4 do not know
that answer, so they are asked to update first. Any other sign-in from an app
too old hears the same request to update, whether the device is known, taken
or never was, so it tells no one who has Mohur.

## The server's certificate

Partners and apps reach a server only over TLS with a certificate that
browsers trust, for its own name. Unless the operator gives a certificate of
their own, `mohurd` gets one from Let's Encrypt (`internal/autotls`, with the
ACME client of `golang.org/x/crypto/acme`). Let's Encrypt checks the name by
connecting to it on port 443 with TLS-ALPN-01, which `mohurd` answers itself,
so nothing listens on port 80. A certificate is asked only for the name given
at install, and only on the server's own schedule: a connection never starts a
request or waits for one, so a browser that arrives before the certificate is
refused at once instead of hanging.

Each attempt is one order with one check. Its outcome is logged in plain
words: ready, with its end date, or why not, in Let's Encrypt's own terms,
such as a name that does not point at the server, a CAA record, or port 443
closed by the hosting provider's firewall or the server's own. The attempts
follow after 2, 5 and 15 minutes, an hour, then three and six hours. They
never make more than four failed checks of the name in an hour, as Let's
Encrypt refuses new orders after five, and a limit Let's Encrypt reports is
waited out between attempts, never inside one. Both are remembered across a
restart, and a restart under either asks as soon as it ends, at the time its
log gives. Otherwise a restart asks again at once, so an operator who fixed
the cause need not wait. Mohur does not use `autocert` for this: it drops the
reason a check failed, opens a second order after each failure, and holds a
connection while it asks, which together hid a closed port and used up Let's
Encrypt's limit on the first real install.

Renewal starts 30 days before the end, or two thirds into a shorter
certificate; `mohurd` looks daily and logs each renewal that fails. What
Let's Encrypt issued is served at once, whether or not the database takes it:
Let's Encrypt issues five certificates of a name in a week, so none is thrown
away. One that could not be kept is tried again every hour, and the log and
the Server page say that a restart is without it. The attempts keep their pace
in memory, and the database has a copy for the next start. When the last
attempt lies after now, the clock was ahead when it was written, so all that
is remembered moves back until the attempt is now: a limit is waited out from
there, never longer than the week Let's Encrypt sets at most. A certificate
that is due for renewal as soon as it was issued, as by a clock far ahead, is
not asked for again before a day has gone.

Let's Encrypt is reached only at public addresses on port 443, each tried in
turn, without redirects or a proxy. It learns the server's name, which is in the
public certificate logs in any case, and the server's address; no e-mail
address is given. Getting a certificate accepts the Let's Encrypt Subscriber
Agreement. `install.sh` says so before it starts the server, and the log gives
the address of the terms, as Let's Encrypt names it, whenever the server
registers there.

The account key, the certificate with its private key, and what is
remembered of failed attempts are kept in the database, sealed with the
instance key under their own names, like the organization key. An account key
that no longer reads is of no use, so a new account takes its place. Only a
CAA record that names the account has to be changed then; the log says so.

A certificate of the operator's own is read again within a minute after its
file changes (`internal/certs`). Files that cannot be used, such as a key
that does not fit, leave the one before in service.

Once the certificate ends, no app and no partner connects, and nothing shows
it before. So the Server page says how it stands: until when it is valid,
where it comes from, when it is renewed, and why that failed or why changed
files are not used. The overview and the rail ask for the admin when less than
14 days or a quarter of its life are left, whichever is shorter; when renewal
is a day overdue; when changed files are not used; and when a new certificate
could not be kept. Under seven days, or an eighth of its life, and once it has
ended, they do so in red. The log says daily that a certificate of the
operator's own ends soon.

## Admin access

An admin signs in with a password (Argon2id) and an authenticator code, or a
one-time recovery code instead of the authenticator. When both are lost, the
server's operator runs `mohurd reset-admin`. It reads only the instance key
and prints a code: six random bytes and a 72-bit HMAC-SHA256 tag over them and
the current minute, keyed from the instance key. The running server accepts it
for an hour, once, and only to set a new password,
authenticator and recovery codes. Whoever can read the instance key can
already open every sealed secret, so the code gives the operator nothing new.
A source has ten tries with wrong codes a minute, and the right one has ten of
its own.

A wrong password changes nothing kept with the account, so only someone who
knows the password can spend its code attempts; wrong passwords are limited
per source address. After four wrong codes in a row with the right
password, codes wait a minute, then twice as long each time up to an hour:
about 35 guesses a day, so six digits take years to guess. A wait never
outlasts its own length, even when the clock goes back. Only the right
password hears why a code was refused: codes wait, the code is the one for
another time so the clocks differ, or it signed in already. Anything else
is "not accepted", the same as for an unknown name. When the server cannot
save a sign-in, as with a full disk, it says that, never that what was typed
is wrong, and the log has the cause.

The password's Argon2id runs outside any database transaction, two at a time,
so sign-ins from anywhere can neither hold up mail nor take the server's
memory. One of the two places is for anyone. The other is kept for those who
proved something first: a session, a setup or reset code, or a browser the
admin signed in from before. So any number of tries from any number of
addresses leaves the admin a way in from a browser they use, and with a reset
code from any other.

A browser is known by a cookie of its own, set when the admin signs in: 16
random bytes, when it ends, 180 days on, and an HMAC-SHA256 over both, the
user name and the kept password hash, keyed from the instance key. The server
keeps none of them. It ends with the password, opens nothing, and spares no
password, code or wait: it only has tries of its own, twenty a minute, and the
kept place.

Every sign-in goes into the log with its source address, and the name only when
it is an admin's. Wrong codes that came with the password are shown under
every page's heading after the next sign-in, with a link to change the
password.

While signed in, the admin changes their own sign-in on the Account page: a
new password, a new authenticator with new recovery codes, or new recovery
codes alone. As in Keybash, each change needs the password and a code proved
in the last ten minutes. Signing in counts, so an admin whose sign-in took
the last recovery code can still set up a new authenticator; after that the
page asks for the password and a code again, checked as a sign-in is, with
the same waits for wrong codes. Five wrong tries in a row end the session.
Each change ends the admin's other sessions and goes into the log. A new
password ends the count of wrong codes that came with the old one. A session
opened or confirmed with a recovery code says how many are left on every
page, as do three or fewer left in any session.

Setup and a reset offer a new authenticator key, kept only in memory and
for an hour; after a restart or the hour, the page asks for the code again
and keeps everything else typed. The authenticator entry is "Mohur" and the
server's name, cut to what a QR code holds; nothing of the organization is
in it. A setup code works for 24 hours; until setup is done, the ten-minute
sweep replaces an expired one and logs where it is, never the code. When
setup or a reset is done, and on signing out, the page empties itself of
the codes entered, the new password, the key and the recovery codes. A
server name typed with letters beyond ASCII is kept as DNS has it, and the
app reads an invite's or a link code's domain the same way.

Two admins may work at once, and a page may stay open for days. So a change
that rests on what the page showed says what that was: the people chosen for
a partner, the partners of a person or an invite, both retention choices, how
a partner stood when it was declined, cancelled or disconnected, and what the
page said becomes of a removed person's conversations. The server compares it
with what holds, in the transaction that makes the change, and changes nothing
when it differs. The page then shows how things are, with the admin's own
ticks kept and what others changed said by name, and the admin decides again.
So someone taken off a partner is never put back by an older page, a shorter
time for messages is always asked about against the time that holds, and
declining a request never ends a connection another admin just accepted. A
choice that already holds is no change, and tells no one. A page that does not
say what it showed is from before an update, and is told to load again.

The pages send each press once. A form, a button or a row starts nothing more
until its answer came, and the second click of a double click never acts, as
the page may show another button at that place by then. An answer goes only to
what still waits for it: one that comes after its dialog closed, also when
that is open again for someone else, or after another domain was typed, never
shows as the answer to what is there now. If it changed something, the page
says so, also when that was an invite whose code no one saw. An older reading
of a list that comes late replaces no newer one. New device removes the
devices and makes the invite in one change, so pressing it again, or on an
older page, finds no device and leaves the first invite working.

What waits for the admin shows on every page: partners that ask or whose key
changed, open reports, a newer release, the domain record and the admin's own
sign-in. The page reads it at each page opened, each minute while its window
is looked at, and when it is looked at again. Lists do not change by
themselves, so no row moves under the pointer. Reading it does not lengthen
the session, which ends eight hours after signing in. When it ended, the
sign-in page says that the last press was not done, and signing in goes back
to the page that was open; signing out does not keep it.

The Partners page says since when a partner is connected, or when it was
asked, in its record from this version on. A key that changes pauses that and
does not move it. The people it counts are those who are there, without those
who left; when the partner stopped answering, it says that the count is from
before. The question before a partner is declined, cancelled, removed or
disconnected says what goes with it: messages and files that still wait here
for it, and who was chosen to write with it.

## Out of scope for the first version

Groups, calls, guests, reactions, previews, history transfer, cloud backup and
mobile apps.

## Storage

- `mohurd` keeps one bbolt file. The organization key, the TOTP seeds and the
  Let's Encrypt account key and certificates are sealed with an instance key
  that lives in a separate root-only file. The key is made only with a new
  database. Before `mohurd` opens one that exists, it checks that the key
  opens what the database holds sealed: the organization key, an admin's
  seed or a certificate record, one being enough, so damage to another does
  not stop the server. A key that is missing, or opens none of them, stops it
  before anything is written, and it says which key to put back; with
  nothing sealed yet, before setup and a certificate, any key does.
- Files in transit wait in `blobs` beside the database, each under a name the
  server made. The folder is opened as an `os.Root`, so neither a name from a
  request nor a link in the folder reaches anything outside it.
- The app keeps one encrypted vault per profile. Its key is protected with the
  operating system's user store (DPAPI on Windows, Keychain on macOS, libsecret
  on Linux) through Electron `safeStorage`. Writes go to a temporary file and
  are renamed into place; a rename Windows refuses while a scanner or an
  indexer has the file open is tried again for about two seconds. A temporary
  file a write could not finish is deleted then, and any left by a stop is
  deleted when the vault is next opened, as it holds what the vault held:
  otherwise it would outlast the organization's retention and an erase.
- A key that is there is replaced the same way. Nothing opens the vault
  without it, so a key is sealed first, the sealing is opened again to see that
  it holds the same key, and only then does a file with it take the old one's
  place. When the operating system asks for the key to be sealed again and that
  fails, or the app stops in the middle, the file stays as it was, the app
  opens with it, and the next start tries again.
- When a removed app erases, when what it held for joining again is deleted
  after its days, and when it joins again and what it set aside goes, the
  vault is written under a new key and the old key is deleted, so no copy of
  the vault from before, wherever one was left, opens again. The
  new key is written beside the old one first, and takes its place only once
  the vault is written under it, so after any stop one of the two opens the
  vault. A new key that cannot be read just then is not deleted before the
  vault has opened without it. When an erase cannot be written, a full disk
  say, and nothing is held to come back, the vault and its keys are deleted
  instead, which needs no room; the app then starts as a new one.
- A second start of the app opens nothing: it brings the first one's window to
  the front and ends, so two apps never write one vault.
- A vault this computer can no longer open is told apart from one it cannot
  read just now: its key does not unseal, as after someone else reset the
  Windows password or the account was copied to another computer, or the file
  is not a vault, or does not decrypt or read. With no vault written yet,
  nothing can be lost, so the key is set aside and a new one made without a
  word: that is so when the app is ended in its first seconds, before Chromium
  wrote the key that seals `vault.key`. With a vault, the app asks, Quit
  being the default and leaving everything as it was; Start again moves the
  vault, its temporary copies, the copies of sent files and both keys into
  `set-aside/<time>` beside them, and opens as a new app, to join with a new
  invite or from another of the person's computers. Set-aside folders are
  deleted 30 days after they were made, at a start, as what they hold must not
  outlast the organization's retention and an erase for good. A file that
  cannot be read just now, or no protected storage, stops the start as before,
  in plain words.

## Backups

Once setup is done, `mohurd` copies its database every day into `backups` in
its data directory and keeps the newest seven, for seven days at most. A copy
is made with bbolt's
`Compact` into a new file, in one read transaction, so the server keeps
working while it is written. Only records are written, never the pages they
were deleted from, so what is deleted is in no later copy. On 64-bit Linux the
database is mapped 8 GiB ahead when it opens, which takes neither memory nor
disk: a write that needs bbolt to map more waits for every read to end, and
under that size no write waits for a copy. A copy is written under a
temporary name, checked, and then given its name by a link, which never
replaces a copy; a copy cut short by a stop is removed by the next one. The
folder is opened as an `os.Root`, so a link in its place is refused. A copy
is not made when it would leave less free room than the database's size and
512 MiB, so the database can always grow. The Server page shows the newest
copy and why the last attempt failed, and never waits for a copy being made.

What is deleted from the server stays in copies for seven days at most, so
what goes is decided by the names' times on every attempt, one that makes no
copy too, and every hour while no copy is due: a copy named seven days ago or
more goes, and so do copies past the newest seven. Copies named after now do
not count, and the Server page shows them apart. Either the clock ran ahead
when they were made, and they would outlast seven days, or it is behind now,
as after a start before it is set, and they are the good ones. So they go
only after they stayed named after now while the server ran for a day, and
while a copy is named before now; a restart begins that day again. The same
holds for a database a restore replaced.

A copy holds the sealed secrets as sealed as the database does; it is of use
only with the instance key, which the operator keeps apart. Files in transit
are beside the database, not in it, and are not in a copy.

A copy is sealed inside itself, since copies are meant to be kept off the
server, where others may be able to change them. Its bucket `copy` holds one
record: when the copy was made, and an HMAC-SHA256, with a key derived from
the instance key (HKDF, `mohur/copy/v1`), over that time and every other
bucket, its sequence, key and value, in bbolt's order, each part
length-prefixed and each record tagged. Without the instance key, no one can
add an invite or a device to a copy, or take a departure out, that the server
would trust once the copy is put back. A copy with no seal, as one made before
copies were sealed, is no copy; after an upgrade, a sealed copy is made a
minute after the start.

`mohurd restore FILE` puts a copy back while `mohurd` is stopped. It runs as
root, takes the lock `mohurd` holds on its database, and holds it to the end,
so the server cannot run meanwhile. The data directory belongs to the
server's account, so every name in it is reached through an `os.Root`, and a
link where `mohur.db` or `blobs` should be is refused before anything
changes. It checks only a copy of the file in the data directory, never the
operator's file itself:

- Before bbolt opens the file, plain reads check what it reads while opening:
  both meta pages are valid, and the freelist they name lies wholly in the file
  and fits its pages. bbolt reads a file through memory, where a short file
  faults instead of failing, and a fault while it opens would leave the file
  open.
- bbolt then opens it in a goroutine that turns a fault into an error. Every
  record is read there, then bbolt checks every page.
- The copy must hold an organization whose signing key unseals with this
  server's instance key and matches the organization's public key, and its
  seal must match what it holds. `restore` says when the copy was made, from
  its seal, so an older copy under a newer name shows, and the seal is not
  part of the database put back.

A copy put back must not undo what was taken away after it was made, nor
give a device number twice, since apps refuse any other device under a number
they saw. So `restore` reads the database it replaces, checked as a copy is
but for the seal, if it is this organization's and opens with this instance key, and carries
forward what only shrinks: departures, devices removed (also with New device),
invites withdrawn, partners disconnected, the people chosen for each partner,
spent recovery and reset codes, a partner's key changed since (paused until
the admin accepts the newer one), and each person's next device number, which
only grows. People who joined since are not in the copy, and the numbers they
had stay taken for them, as do the records of the devices they lost. What was
added since is not carried: people, devices,
partners and admin credentials come again by invite, code, connection or
reset. An admin whose credentials in the copy differ from those it replaces,
other than recovery codes spent since, signs in only after a reset; until
then sign-in answers so for every name.

The database it replaces may be the older of the two, as when a restore is
undone, or a newer copy is put back after an older one. What that database
never knew was not taken away. So each restore writes into the database the
time it took out: from when the copy was made to the restore, wider when the
replaced database shows something added outside of it, as a wrong clock does.
Copies keep these times. Someone who was invited, or a device that joined, in
or after such a time, and is missing from the replaced database with no record
of leaving or removal, comes back; everyone who had a device leaves a record.
A withdrawn invite leaves none, so someone only invited comes back only when
that was in such a time.
Without such a time, what is missing without a record counts as removed, as
it does when the person has 100 removed devices on record, since older
records are gone. A New device since the restore took every device the person
had, so it stands for the ones that database did not know too. Partners
connected in such a time stay disconnected, since the first restore told them
the connection ended; one that was not told is told now, and `restore` names
them all. A virtual machine rolled back to a snapshot has no such time written
down.

When there is no such database, as on a new server, or it is damaged, nothing
tells what happened since. Then every person's next device number, and the
first one for anyone new, moves on by 32, never past 127, and the first never
past 96, so a new person always has 32 numbers. A new person's record keeps
the number it began with, so someone only invited still counts as one who
never had a device: their invite can be withdrawn, and their user name is
free again. The admin signs in only after
a reset. `restore` says what may be back: the people, devices and partners in
the copy.

A partner may have accepted our request, or missed our acceptance, since the
copy was made. So after every restore each request that waits in the copy,
and each acceptance, is sent again; a partner answers a repeated one as it did
the first.

Either way, every invite in the copy stops, as one used since would work
again, and reset codes made in an earlier minute than the restore no longer
work. In the copy, one-time prekeys are dropped, since apps may have handed them out
since, and so are link codes, which may have been used since. Records of files
in transit that are gone are forgotten, and files the copy does not know are
removed after the swap. The copy may hold an older
signed pair: the server tells each app which pair it holds, and an app whose
current pair is newer gives it back within a minute. The database it replaces
is kept with the copies, so the restore can be undone and what that database
holds goes within seven days, as from any copy. One read as this
organization's becomes a sealed copy, made as the server makes copies, from
a copy of the file, through the folder's `os.Root`; restore takes it like any
other: what was added since the first copy comes back, and what was taken
away since stays away. Any other is kept as it was, by a link. Either is named `replaced-TIME.db` for the restore, apart
from the daily copies, so it never meets one made in the same second, does
not count among the newest seven, and goes seven days on. Either is kept
before the rename, which leaves no moment without a
database. A link where the copies' folder should be is refused like the
others. A refused restore changes nothing.
