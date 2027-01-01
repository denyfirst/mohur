# Status

2 January 2027. v0.4.0 is released; no users yet.

## Works, with tests

- **Server (`mohurd`)**: a certificate from Let's Encrypt that the server gets
  and renews itself, or the organization's own; first-run setup with a
  one-time code that only root can read and that never goes to the log,
  admin sign-in
  with password and authenticator code, the code asked on a step of its own
  and all three checked together, an admin reset by the server's
  operator (`mohurd reset-admin`) for a forgotten password, an Account page
  where the signed-in admin changes the password, the authenticator and the
  recovery codes, the domain record
  with its name as DNS providers want it typed, and its **Check**, which also
  says when a provider put the domain on the name twice,
  people and one-time invites, partners by domain (connect, accept, remove,
  accept a changed key), per-partner choice of who may write (no one until
  chosen, per partner or per person and in the invite, enforced by the server), the app API and signed federation
  between servers. Apps hear of changes to people and partners at once.
  A partner that is slow or cannot be reached keeps no contacts read past
  four seconds and stops no mail. A partner's notice that its people
  changed keeps its list until it is read again, reads it once before the
  apps are woken, and notices that keep coming do so at most every ten
  seconds; a list read before the notice is not kept. What a list repeats is
  not checked again, and one that takes long to check rests before the
  partner is read again.
  The Partners page says when a request went unanswered for 30 days, with
  **Ask again**, and when the partner's admin has to add this organization.
  Mail for a partner that cannot be reached waits on the sender's server and
  is tried again less and less often, each conversation in the order it was
  written; a file the partner has no room for holds up only its own
  conversation. Mail waits on servers 30 days in all.
  A Server page shows the running version and, on Check now or a daily
  check an admin turns on, whether a newer signed release is out;
  `sudo mohurd upgrade` installs it. The server copies its database every
  day, sealed with a key from its instance key, and keeps the newest seven,
  for seven days at most, which the Server page shows;
  `sudo mohurd restore` puts one back. An app its server does not know after
  that, or one that was removed, offers Join again: it keeps its
  conversations for a new invite or code from the same organization. The
  People page shows which app version each person runs, and an app too old
  for the server is asked to update, unless its computer was removed: it
  hears that instead, and does what a newer one does then.
  A person has up to five devices, numbered from 1 to 127, a number never
  given twice. The first joins with an invite; the person
  adds each further one from a device they already have, with a one-time code
  that works for ten minutes, and the server signs the new device only once
  the device that showed the code approves it with its own key. A new
  computer whose answers were lost, or whose network was down for days, still
  finishes being added, and no computer's own clock decides that a code is
  over. Each device gets its own mail, and a message that leaves one out is
  refused and goes again to all. A removed device that comes back is told of,
  and what it sends says where it came from.
  The People page lists each person's devices, which device added each and
  when, its app version and the day it last signed in, and an admin can
  remove one; the last one stays until New device, which makes the new
  invite in the same change; until the person joins again, colleagues and
  partners can still read their conversations. A new invite never takes over
  someone already invited: New invite renews the record the page shows and
  keeps the name of someone who had a device, an invite and its partners are
  made together or not at all, a withdrawal never removes someone who joined
  meanwhile, and the invite dialog warns while the domain record has not
  checked out. A join whose answer was lost is answered again with the same
  certificate, for the same keys only, also after the person went back to what
  the app set aside and joined again. A partner whose server
  is older than several devices is marked Must update on the Partners page,
  as messages between the two wait until it updates.
  Removing someone who joined takes one step: their apps are signed out and
  told, what waits for them is deleted, their user name is never given again,
  and for 90 days colleagues' apps and the partners they could write with are
  told, signed by the organization key; the People page lists who left.
  On the Server page an admin chooses how long the organization's apps keep
  messages (no limit, a year, 180, 90, 30 or 7 days) and whether a removed
  person's app deletes its conversations, and sees what the server itself
  keeps and for how long; handled reports go after 90 days.
  The admin pages follow the system's light or dark scheme until the admin
  picks light, dark or the system again; the admin account keeps the choice.
- **Desktop app**: join with an invite after verifying the organization, a
  contact list of colleagues and partners, one-to-one messages with delivery
  and read receipts and their times, files up to 100 MB (each shown before it goes, drawn by its kind
  from its name alone, and saveable again by its sender for 30 days), an
  encrypted local vault protected by the
  operating system, a new signed prekey and post-quantum prekey every week
  (a replaced pair kept for 63 days, while a message can still name it, and
  a session nobody answered given up by its sender after 30 days), a
  message that waits in the app while its own server cannot be reached, or
  while the recipient's organization cannot take it yet, and is tried again
  less and less often without holding up messages to anyone else, saying why
  it waits where that is known, a message
  and its receipts saved before their first try (so quitting loses none, and
  a lost acknowledgement loses no receipt), one that cannot go to one person
  holding up no one else's and saying why when it is refused, a large file
  going up or coming down while mail goes on, unread counts that
  survive a restart, a Refresh button for the contact list, deleting a message
  or a file for oneself on all of one's computers, with the mouse or the keys,
  while the other person keeps theirs and is not told, blocking a
  person on all of one's computers and reporting someone to one's own admin, the
  privacy page and terms of use shown in the app (joining accepts them),
  crash reports that stay on the computer and go right after a crash of the
  window, or at the next start, a window that is opened again when its page
  crashes, an installed app that takes no setting from the environment and no
  switch on its command line, and a colleague or partner who left: the
  conversation stays readable, says so and takes no new message. An app whose organization
  removed it says so, stops and keeps its conversations, unless the
  organization chose that it deletes them. An app deletes messages older than its organization keeps them,
  counted from when they reached it, and says so in every conversation; a
  wrong clock on its computer, or at its server, deletes nothing early while
  the app hears its server, nor for thirty days of use without it.
  Several devices: **Your devices** lists them and adds a computer with a
  code, and both computers show the same six-digit number before **Add**;
  a message goes to every device of the recipient and, as sent, to the
  sender's other devices, with its file; reads, deleted messages and blocks pass between a
  person's devices; a computer added to one's account shows as a notice on
  the other devices, not on the one where the person pressed Add, with
  **Remove it**, and partners see one line that a device was added; a removed computer deletes its keys and conversations. One that
  another of the person's computers removed, which may be a stolen one,
  hides the conversations for 7 days first, says which did it, and gets them
  back if it joins again. A new computer starts empty.
- **Tests**: Go end-to-end tests run three organizations over real TLS and DNS
  and check refusals: an unconnected organization, a replayed or altered
  request, an old request, a forged device certificate, a sender outside the
  partner's domain, a DNS-only key change, a rebuilt partner, records that do
  not agree, private addresses, untrusted certificates, reused invites, a
  removed person, a wrong device key, cross-site admin calls, a partner's
  request that is accepted after its key changed, a stranger's many names
  that hold one waiting request while a real partner still gets in, a
  declined owner that asks again, and requests, acceptances, declines and
  removals that could not be delivered, which are sent again until both
  sides agree, and a partner that never heard its connection end, which is
  told so on every path while no one else is. Key changes are tested: a
  rebuilt partner that asks again, paused at once and connected once its
  key is accepted; one that never asked, asked again; a request from before
  the change, replaced by either side connecting again; an earlier key that
  comes back; a key that changes again; our request paused; a check at
  start; and an older server's request, kept and shown, which no other key
  or replay can make. What a partner's answers show of its version is
  tested: only an older Mohur's own refusal marks it, never a firewall's
  page or a later release's; a later release that no longer takes this
  version's requests says this server must update; the mark survives a
  restart and answers that show nothing, and goes once the partner signs as
  this version does; and the Partners page says since when mail waits.
  Our own requests are tested to their end: one the partner dropped after 30
  days, or that never got through, says so and is a new one when asked again;
  cancelling it owes nothing, while one the partner may have is told of until
  it hears; one the partner cannot check says its admin has to add us, after a
  new key too; and Connect on a request taken back meanwhile connects no one
  until the partner accepts, also when its acceptance overtakes the answer.
  Strangers' lookups are tested: one source holds one place and starts its
  share of a minute, however many it asks for, while another's go on; what is
  put off counts toward nothing; and a lookup of a server or a DNS server that
  never answers ends by itself.
  A partner's list is tested: a certificate or departure kept from the last
  list is not checked again, and one that differs in any field, or came under
  another key, is; one bad device ends the check of its person; and a partner
  whose lists rest is read only so often whoever asks, loses no notice, is
  not said to be away, and holds up no stop.
  A partner's clock is tested: how far off it is, read only from Mohur's
  own answers with a time; a request too far out told why on every way in;
  the app told why its message waits; and the page showing it until the
  clocks agree.
  Partner access is tested
  end to end: no one crosses until both sides choose; a person who was not
  chosen cannot list, fetch keys of, send to or upload for the partner; a new
  person is shown to no partner unless their invite or the People page
  chooses one; the partner sees only chosen people and its
  server's direct attempts are refused; bad and cross-site access changes are
  refused; a removed person's access is not inherited by a new one with the
  same user name; a waiting app is woken by a new partner, and a partner's new
  person reaches another organization's app without the one-minute wait.
  Two admins at once are tested, in the store, over the admin calls and on the
  pages in a real browser: access, a person's partners, a renewed invite,
  retention, a removal and the end of a connection decided on an older page
  are refused and change, announce and tell nothing; of twelve retention
  choices made on the same page one is saved; accepting and declining a
  request at once leaves both organizations agreeing; a choice that holds
  already wakes no app; a page that does not say what it showed is told to
  load again.
  How the admin pages behave is tested on every change in a real browser, with
  the server's answers played and held back: a button pressed again sends
  once, and the second click of a double click presses nothing; a row does one
  thing at a time; an invite made after its window closed is told on the page;
  a question never takes the place of another that is open; what a partner's
  end takes with it is said, and only a yes sends it; notices go when their
  page is left; signing in again goes back to the page, and after signing out
  to the overview; setup and a reset asked for their code again keep what was
  typed; and once setup, a reset or a session is over, no code, password or
  key is left anywhere on the page. So are the app's window for a policy page
  that cannot be shown, on each join view, and for what a file's Save button
  says; and a second start of the app opens no vault and no window.
  The server's tests cover what waits for the admin, the count of a partner's
  people without those who left, since when a partner is connected through
  every step a connection can take, and a second New device.
  Refresh reads partners afresh at most six times a minute per person, and
  never on any value but `fresh=1`.
  Mail for a partner that is cut off, busy, unable to store it now or
  refusing our signature waits on the sender's server and is tried after
  30 seconds, then twice as long each time, at most every ten minutes;
  later mail goes behind it, and all of it arrives in order with its file,
  on every device it is for, the file going once. Held mail is
  dropped when its sender is taken off the partner's list, also while it
  is being sent, one by one after a refusal or between a message's files,
  when the partner refuses it, where only the refused
  envelope of a batch goes, or when the partner is removed, with its wait,
  and then holds up nothing behind it; a held file stays until the last
  envelope that names it has gone; a paused connection keeps it; at most
  5,000 wait for one partner. A partner that is slow holds up no other,
  and one that runs an older Mohur is sent no file until it answers as
  this version. A partner keeps mail that waited on the way only for the
  rest of its 30 days, and a clock ahead gives none extra; a message waits
  no longer than its file.
  A file the partner has no room for, whether by its sender's bound, the
  partner's or the disk's, waits with what was written after it in its
  conversation, and is not sent over and over; the others' mail goes, at
  once from then on, and all of it once there is room. Files that each take
  longer than one may stand still go through a slow line in one round, with
  new mail going meanwhile, a file that stands still is given up for a
  while, and one the partner already has is not sent again. While the
  partner comes and goes at random, each of four conversations with files
  arrives whole, once and in order.
  Each device has its own bound of 10,000 waiting envelopes and 64 MB: a
  full one holds up none of the person's others, a copy for one's own full
  device is left out, a colleague's app waits when every device of the
  recipient is full, and a partner's mail for such a person is left out
  while the rest of its request goes. One sender may take a quarter of a
  device's bound and one partner's people together a half, so a flood from
  one, or from people a partner makes up, leaves room for everyone else.
  Mail kept by earlier servers gets keys that name its device, sender and
  size when the store opens. Two tries of one file at once keep the
  first to finish, a file cut off when a server stopped stands in no
  later try's way, a full disk is answered so that the sender tries again,
  files no record names are removed, and a partner that refuses a message
  as malformed has it shown as not sent.
  Files waiting are bounded: 5 GB from one sender, 20 GB from one
  partner's people together, and 2 GB kept free on the disk, counting
  uploads still coming in by the size they declare. Past a bound, our
  person is told why, a partner keeps the message and tries again, and the
  admin's log names the partner at most once a minute, and only once its
  signature checked; mail goes on throughout. A file longer than it
  declared, or for someone who leaves while it comes, is not kept.
  The log does not say who writes with whom: no address, and no person
  beside a partner, also not when a file, mail or a request for keys gets no
  answer or is refused. Every test that runs a server checks its log for
  that.
  Reports reach only the reporter's own admin; the partner hears nothing.
  Malformed addresses, reports about oneself, about no one here, about
  someone who has not joined and about anyone at an organization that is not
  connected or that the person may not write with, unknown reasons, long
  notes, a sixth report in a minute, also from another address, and cross-site
  admin calls are refused. A note is sealed at rest and does not open if it is
  moved to another report. What a person may paste into a note is fuzzed: no
  control character and none that reorders text reaches the admin. Open
  reports are capped, for each person and in all, also with a pile from before
  there was a cap for each; all of one person's are handled at once without
  one that came since; handled ones are pruned; and damaged records keep no
  other report from being sent, listed or counted. The Reports page is tested
  in a real browser with reports from real apps.
  The admin reset is tested the same way: a code from the instance key lets the
  admin set a new password and authenticator once, within the hour; expired,
  altered, malformed, foreign, reused and cross-site attempts are refused, as
  are a wrong authenticator code and an eleventh try in a minute; the old
  password, recovery codes and sessions stop working. The Linux install lab
  runs the command with sudo against the sandboxed service.
  Admin sign-in is tested for what it gives away. Wrong passwords, however
  many, spend none of the account's code attempts and are refused as an
  unknown name is. After four wrong codes in a row with the right password,
  codes wait a minute, then twice as long each time up to an hour, and a
  wait takes neither the right code nor a recovery code. A clock that went
  back cuts a wait to its own length. Only the right password hears that
  codes wait, that a code is the one for another time, or that it was used
  already. A password check waits outside the database for one of two
  slots, and a password replaced meanwhile does not sign in. Every sign-in
  is logged with where it came from, never with a name that is not an
  admin's, and wrong codes that came with the password show on every page
  until the password changes.
  The Account page is tested the same way. Its changes need the password
  and a code proved in the last ten minutes, signing in included, and are
  refused with 428 otherwise; an admin who signed in with the last recovery
  code can still set up a new authenticator. A confirm counts wrong codes
  and waits as a sign-in does, five wrong tries in a row end the session,
  and cross-site, signed-out and malformed calls are refused. A new
  authenticator takes only a code from its own key, kept an hour for its
  session alone, and replaces the recovery codes; every change ends the
  admin's other sessions, and no password goes into the log.
  Setup and a reset keep the key they offer for an hour, in memory only;
  after that, a restart or a code replaced meanwhile, the page asks for the
  code again and keeps the rest, and a wrong authenticator code asks only
  for another. The authenticator entry names the server and always fits a
  QR code. An expired setup code is replaced within ten minutes, or at once
  when the page meets it, and the log says where. Setup, a reset and
  signing out leave no code, key or recovery code on the page. A server
  name and an invite's domain with letters beyond ASCII are read as DNS
  has them, and nothing that would read as another name is let in.
  The admin's colour scheme is kept with the account and the page is drawn
  in it; before sign-in the browser's copy draws it only when it is one
  cookie holding `light` or `dark`, and an unknown word, two cookies or
  any other bytes follow the system. Unknown schemes and signed-out or
  cross-site picks are refused, and a new password keeps the scheme.
  Tests use `*.e2e.test` names, so lab entries in a hosts file cannot collide.
  The Domain page offers the record's name for each zone the domain can be
  managed in, the registrable domain first; Check finds a record a provider
  put the domain on twice, says which name to type instead, and does not take
  another organization's record there for this one's. Each way a record can
  be wrong is told apart, on the Domain page and to a partner connecting: no
  record, more than one, one that cannot be read, DNS that did not answer
  (which keeps the mark), and another server answering at the name. The app
  tells them apart the same way when a person joins or adds a computer, so
  DNS that did not answer is no missing record, and reads a record as the
  server does: both test suites read the same records, with spaces at the
  end, empty and unknown names, and names a JavaScript object already has.
  The app's end-to-end test
  runs two real servers and two engines with libsignal: joining, contacts,
  messages and receipts, a 3 MB file, a restart, unread counts and their
  read marks (kept across a restart, odd addresses refused), blocking (nothing
  kept or answered, sending refused, kept across a restart, keys still in step
  after unblocking, no request sent), reports, the vault on disk, a
  search of both servers' databases, files and log for a message, a file
  and a report note, a
  certificate from the wrong organization, and an app too old for its server,
  which is asked to update without spending its invite; an empty file, a file
  name with a direction mark, and the sender saving its own file again with no
  server (a changed copy and a server's odd file name refused, nothing written
  outside the copies' folder), its copy deleted with its message and when a
  removed app erases; a message marked read only once it is seen, with when
  it arrived and when it was read (both kept across a restart), and no read
  receipt to someone blocked or who left; the weekly signed pair (a message
  sent to the replaced pair still opens, partners get the new one, the
  replaced one goes after 63 days and not a moment before, a pair the
  server did not take is offered again and never made anew, a server
  holding an older pair gets the current one back once, and odd or missing
  ids from a server are not believed), a sender that starts again after
  30 days without an answer but goes on in an answered session, and a
  message that cannot go yet: tried again after 5 seconds, then twice as
  long each time, at most ten minutes apart, at those times also while the
  app waits for mail, never while its server cannot be reached or once the
  app stopped or was removed, at once when the server takes mail again or
  the same person or partner does, no sooner for what went to anyone else,
  with why it waits, still readable after its tries, and marked not sent if
  the server refuses it, until a receipt shows it arrived after all; a lost
  acknowledgement that loses no receipt and makes no second one; further
  tests check the organization check, invite parsing and that sessions are
  post-quantum.
  Without servers: file names (every character of Unicode that shows as
  nothing, runs of blanks, Windows' reserved characters and device names,
  desktop.ini, trailing dots, long names counted as Windows counts, their
  extension kept when sent, when they come and when saved), what can run and
  what Windows acts on by itself, also once a crafted long name is cut to the
  room its folder leaves, saving (marked before it holds anything,
  whole before it has its name, nothing left behind and the old file kept
  when it fails, the mark read back on Windows),
  a picked file that goes once, only with its token and only to whom it was
  picked for, kinds and labels from names, the kept copies (checked, offered
  for 30 days, swept as the app starts, ids that are not ids name nothing),
  and no hidden or direction character anywhere in the app's code.
  A wrong clock, without servers and with: one that jumps ahead by days or a
  hundred years deletes no message and no sent file's copy while the server
  cannot be reached, nor does this computer's clock or the server's alone;
  both together do, to the moment; an app that hears no server still deletes,
  by the days it sees and later after a long stretch; a clock a year ahead,
  set right within thirty days of use, has lost nothing; days closed or
  asleep with no server do not have a right clock called wrong, and a jump
  while the app runs does; a computer that was
  behind loses nothing once it is right, and what one ahead wrote stays no
  longer than the rest; what a removed app hides goes by either clock; a
  message that comes after the clock went back is unread and its sender hears
  when it is read, on the person's other computer too, and what 0.2.0 counted
  as read stays read; a sender's time is believed only from 2026 to when the
  message came (future, past and malformed times, from one's own computers
  too); no wait grows as the clock goes back; a message that waits for its
  sender to be checked is dropped once both clocks say its 30 days are over;
  and keys dated ahead are replaced at once.
  Receipts without servers: a time is believed only between sending and
  arrival (future, past and malformed times), read never before delivered,
  the first time stays, nothing moves back, only one's own sent messages that
  are named change, at most 500 ids count, reading is told once and in
  batches, and never to someone blocked or gone or by a removed app.
  The outbox without servers: a message is shown and saved the moment it is
  sent, however long the app waits for an answer to something else, and three
  typed while the network stalls go in order, once each, when the app starts
  again; one the computer cannot save is taken back and goes nowhere, whatever
  is sent meanwhile; one written while older ones wait for the same person
  goes behind them, and a receipt behind none; one a receipt showed arrived
  is not marked not sent by a refused second try. A message saved there before
  its first try goes after a restart, one cut off by an older app is shown as
  not sent, quitting waits for a send that is ending, for what was just typed
  to be saved, and for the step of the round in hand, whichever step that is,
  then begins nothing more and ends the wait for new mail at once (as does a
  quit while the app starts), keys that do not check
  out keep only that person's messages waiting, a partner no longer trusted
  and a refusal at the first try say why, nothing is refused while the server
  cannot be reached, is too old for this app or does not know it, and a
  contacts read during a pass that removes someone who left and what is older
  than the organization keeps sends nothing twice and nothing taken out.
  A message to someone between devices waits, says why, and goes to the new
  device alone; one that waited for a partner's new key is marked not sent
  once the partner is removed. With a vault on disk: a copy of the file taken
  each time the app stores a session, while messages open or ones that waited
  do, is opened as after a stop at that moment, and no message or receipt is
  missing.
  A partner that set up its server again, without servers, with two apps
  that have real keys: its people are listed again with their new devices
  and the conversation goes on both ways, with one notice; a message from the
  new server before the contacts are read again opens; what waited to go
  there is marked not sent, whether the contacts or a refused try showed the
  change; a message whose person changed on the way, or who left, is not
  tried again; a new key from our server that the DNS record does not hold,
  or with no DNS answer, changes nothing, and the old server's devices open
  nothing after the change; who left and who is blocked stay so; and
  certificates that do not read as one are dropped.
  Blocking without servers, with real keys: a computer added later is given
  whom the person blocked, from the one that approved it at once, and keeps
  nothing from them and answers nothing; one that missed a change has it
  within a week, by a clock forward or back, and when devices change; the
  latest change wins in whatever order the changes come, whole lists
  crossing too, and one made after days closed or asleep with no network is
  dated by those days; a clock a year ahead or behind decides nothing for
  good; a time far ahead is taken as a day ahead, two changes at one moment leave the
  person blocked, an older one changes nothing, and a time two days past both
  clocks in an older vault is taken back; from a removed computer a block is
  taken and unblocking is not; a list gives each change that reads as one,
  at most 500; what waits for someone blocked does not go, receipts dropped
  and messages shown as not sent, also when the block came from another
  computer in the same batch and in an older app's outbox; someone blocked
  leaves no line and does not move up the list; a removed app passes nothing
  on and keeps only messages waiting, older ones too; and a change waiting to
  be passed on outlasts what the organization keeps.
  People no longer listed, without servers, with real keys: a partner
  disconnected or no longer letting this person write keeps its people's
  conversations listed with their unread messages, says so, and once
  connected again only someone not chosen stays apart; a partner that set up
  its server again without someone keeps the conversation under the address;
  a colleague whose departure was missed stays to be read; a stranger's
  message that could not be opened leaves nothing, no line, pin or session.
  Partner keys in the app, without servers, with real keys: a key the app
  holds is not looked up again, so a spoofed DNS answer changes nothing and
  messages go on; a partner never seen is taken only when its DNS record
  gives the key our server lists, also when the server made that key itself,
  and a new key only then, the old one held meanwhile with nothing sent and
  the conversations and the list of people saying why, which tells DNS that
  did not answer from a record that gives another key and a new key from a
  first one; a message from such a partner, or one that
  comes while the list cannot be read, waits in the vault, acknowledged, and
  opens in the order it came once the key is confirmed, with later ones from
  the same sender behind it; what still does not check out then is dropped
  with a line; at most 500 wait, of 4 MiB in all, for 30 days, each one
  past them dropped with a line; and a list with odd partners, or one named
  twice, takes the first that reads as one.
  Floods without servers, with real keys: 40 made-up senders certified by
  their organization, whose messages do not open, leave no pin, session or
  conversation and cost one read of the list; a stranger is kept once
  something they sent is, not for a receipt or a message that does not read,
  and stays once the list names them; a message that does not read, as JSON
  or as a message, with an id of 190,000 characters or one not of the app's
  form, is dropped with a line and logged as that alone; 400 messages that do
  not open leave one line that says so, moved to the end by the next one, and
  another the day after; 230 people of one organization leave such lines in
  200 conversations, which go once the list names them no more, but not where
  something was written or for someone blocked; a file whose blob,
  key, iv, hash or size does not read as one is dropped; text loses control
  characters but tab and line ends, and lone surrogates, in a copy from
  another computer too; one sender has 1,000 messages or 4 MiB kept a day and
  one organization 16 MiB, the rest opened and not kept with one line, and
  the next day's kept again; past 256 MiB nothing more is kept, with a line
  and a bar, until there is room; pins of people no longer listed go unless
  the app holds a conversation, session, block, departure or message waiting
  for them, and those of a partner held stay; of those it holds only a
  session with, 200 of each organization stay, the last to leave the list, and
  what one of them sends once listed again opens; a list naming 200 new people
  at each read keeps 200 pins; the window gets the open conversation alone,
  its newest 300 messages; and a directory changing every second is read
  once in 30 seconds.
  Words without servers, on Node's mock timers: a refusal is said in the
  server's words, signs in once a round and is asked after 15 s, 30 s, 1, 2
  and 4 minutes, then every 5; the network or a busy server every 5 s, and a
  refusal after it from 15 s again; coming back to the window asks at once
  after a refusal, at most every 10 s, and not after a network failure; a
  server set right ends the trouble and the longer waits; our own
  organization's key changed reads and sends nothing and says so; an app the
  server is too old for or does not know asks every minute; a certificate
  failure is told apart, with this computer's date for an expired one; what
  stops a round is sorted by Node's code and the answer's status; a request
  that fails keeps Node's code; stopping the app ends a wait of minutes; the
  window hears of a clock 5 minutes or more off, and of one that moved 5
  minutes, and not of every second. The window lists a partner named as this
  organization, or as another partner, apart under its domain, and gives the
  date with its year. End to end, the lab server without its CA is a
  certificate failure.
  The window's page: a text typed for one person is never another's, one that
  was not sent comes back to where it was typed, in order and before what was
  typed since, the reason stays with that person, a removed app keeps none of
  it, a refused message says why itself while what left no message is an error
  of its own, and every element and icon the window names is on its page.
  The vault on disk: a write that cannot finish leaves no temporary copy, and
  one Windows holds up for a moment is tried again; opening the vault deletes
  the temporary copies earlier writes left, and no other file; the key is
  made once, sealed, and sealed again when the system asks; a sealing that
  fails, or does not open to the same key, leaves the key file as it was, and
  so does a rename that fails; a first key that would not open is not kept and
  never takes the place of another; a new key that cannot be read just now
  stays until the vault opens without it; a new key leaves
  no copy from before that opens, and a stop before or after the vault was
  written under it leaves it opening with one of the two, with a half-written
  or unused new key dropped; a new key not yet in place is put there before
  another is made; one that cannot be made or used leaves the vault under the
  old key; and removing the vault deletes it, its copies and both keys. An
  erase, the end of what was held, and joining again are saved under a new
  key, and a removal without erase keeps the key; a new key that could not
  be made is made at the next save; and an erase that cannot be written
  deletes the vault unless something is held to come back. A key that does
  not unseal or is no key, and a file that is no vault, does not decrypt or
  holds no state, cannot be opened, unlike a file that cannot be read just
  now; with no vault written, the app begins anew without asking, the key and
  the copies of sent files set aside; with one, the person is asked, no
  leaving everything as it was and yes setting it all aside, each time in a
  folder of its own; set-aside folders go 30 days after, and no folder of
  another name. The real app on Windows, told at a start to seal its key
  again: it does, and opens with the same key after that; when sealing fails,
  or the app is ended in the middle, the key file stays as it was. The real
  app, on three profiles at once: ended in its first seconds, it starts again with a new key; with a damaged vault or a key that
  does not unseal it asks, Quit leaves everything, and Start again opens it as
  new.
  A window whose page ended: it is opened again, whatever ended the page, and
  says so until that is read; after three times in ten minutes the person is
  asked, once, yes beginning the count again and no quitting; one that ends
  now and then is never asked about, and a closed window is not opened. The
  crash reports go, and nothing else of the crash reporter's.
  The installed app: every setting that the shipped libraries read is taken
  out of the environment, before any of them is loaded, and what Windows gives
  each program stays; only a profile's name passes on the command line, in no
  other spelling; neither of Node's two settings makes the app trust a server
  whose certificate this computer does not; the window is given its own files
  and no other. The Windows package's own check, against a small package made
  for it: each file too many, missing or changed is named, each of Electron's
  switches set the wrong way, and each thing it asks of Windows beyond what it
  needs.
  Licences: what `mohurd` links and what `mohurd licences` prints are the same,
  each text is the one its version came with, and docs/third-party has a line
  for each; the same holds for the packages that ship in the app, which carries
  the texts where people can read them. The app's packages that are installed
  are those the lock file names.
  The privacy page: each field of each record the server keeps of a person has
  its words there, each number of days, minutes and copies there is the one
  the server and the app go by, and after a new invite the old computer deletes
  its conversations and the new one starts with none.
  QR codes: every length up to the longest is drawn as Keybash draws it, with
  each of the eight masks, and reads back as what it was made from, Mohur's own
  authenticator entries among them.
  The build of that package, in a repository of its own and with stand-ins for
  npm and Node: a tag that is unsigned, a stranger's, not on `main` or not
  there is not built; nor is one that a script changed here would check, or a
  dry run with a change, whether git shows it or was told not to; the files are
  the tag's although the checkout is further on and holds changed, new and
  ignored files; no setting of npm, Node or Electron reaches the build; each
  step that fails ends it and leaves nothing. CI then builds the real package
  of every change on Windows and prints the hash of each file in it.
  The real package was tried on 25 December 2026, before and after: nine ways
  to run other code in it, to debug it or to stop it with a setting were open
  and are closed. It starts, starts again on what it sealed before, and with a
  switch says why it does not.
  Files without servers: a file going up or coming down holds up no message
  and nothing queued; someone blocked before is not uploaded to, someone
  blocked while it went up gets no message, an app that set its
  conversations aside meanwhile sends nothing from them, and a file whose
  message went while it came down is not given.
  The store deletes collected mail at once and mail and files after 30 days.
  The policies use only what the app can show, every promise names a test
  that exists, and the app holds no address of denyfirst's.
  Updates: a release list is believed only with denyfirst's signature
  (checked against a real `ssh-keygen` signature, and refused when altered,
  signed by another key or for another namespace, or malformed); checks
  reach only GitHub on public addresses and port 443, are spaced a minute
  apart, and run daily only once an admin turns that on. A signed list older
  than one seen before takes nothing back, also after a restart or when the
  database takes no write: the newer release stays announced and the page
  says what GitHub named; a list of another product signed with the same key
  is no release. `mohurd upgrade` says what GitHub named, calls it an error
  when that is older than what runs, and
  installs the latest release straight from any older one, only when it is
  newer and its hash is on the list, restarts only mohurd units, each of them
  also when one before it fails, and keeps
  nothing older: every service that does not come up is named with the line
  that shows why. It asks three times when GitHub cannot be reached, never
  again for what does not verify, and says when it is the server's own name
  server that gave nothing, as the Server page does; the admin calls refuse
  other sites, signed-out browsers and malformed choices.
  Never an older release: the database keeps the newest release that
  opened it, by number (v0.10.0 after v0.9.9), and an older release refuses
  it before writing anything; restore refuses a copy of data a newer
  release opened and a database a newer release opened, even one with no
  organization yet, and what it puts back keeps the newest; install.sh
  refuses an older release, and a program that does not run on the server, and
  leaves the program in place; it restarts each service that runs the program,
  and names one that does not come back; a development
  build neither checks nor moves it, and a value that is no release name
  holds nothing back. Tested in Go, and in the install lab on systemd.
  Certificates: a test ACME server issues the certificate end to end, checking
  the name over TLS-ALPN-01 against the running server; one order with one
  check is made for the server's name, and none for other names or for any
  connection; before there is a certificate, every connection is refused at
  once; the check's certificate goes only to the check, and only while it
  runs. A failed check is said in Let's Encrypt's own terms, after one order
  and nothing given back: a closed port with the firewalls to open, a name
  that points nowhere, another server on the port, and what a CAA record in
  the way has to allow. A limit Let's Encrypt reports ends the attempt at
  once and is waited out, also across a restart; failed checks stay at four an
  hour however short the waits, also across a restart. A restart under either
  asks as soon as it ends, at the time its log gives; otherwise a restart
  asks again at once. The certificate is kept sealed, served again after a
  restart without asking and renewed before it ends; a kept one for another
  name, or one that has ended, is not served. With a database that takes no
  writes, one order is made, what it brought is served, the attempts keep
  their pace, and the certificate is kept once the database takes it, also
  when Mohur is stopped as it comes. Attempts written by a clock an hour to
  20 years ahead make no start wait longer than Let's Encrypt's limit, nor
  ask before it ends, and no wait is longer than a week whatever was
  written, over 20,000 random cases. A damaged account key is replaced. The
  Server page, the overview and the rail say what the certificate needs,
  tested in a real browser for each way it can stand and with files replaced
  while the server runs; certificates of a day to a year are judged by their
  own life. Of the operator's own files, one that does not fit its key, is
  missing or holds no certificate leaves the one before in service and is
  told on the page and once in the log. Let's Encrypt is reached only
  at public addresses on port 443, the next one when an address does not
  answer, without redirects or a proxy. The store refuses
  odd names and sizes, and a value moved to another name, altered or opened
  with another instance key. The server makes its instance key only with a
  new database, and does not start with one that is missing or opens nothing
  its data holds sealed (the organization key, an admin's seed or a
  certificate record), saying which key to put back; the Linux install lab
  checks both under systemd. The server takes either a certificate of its own
  or one from Let's Encrypt, never both. The Linux install lab also installs
  with the lines in INSTALL.md and a certificate from Let's Encrypt that
  cannot be reached, and checks that the install says why and still shows the
  setup code.
  The setup code: the server writes it to a file only its account and root
  can read, grouped for typing, and only that file's place to the log; a new
  code replaces the file, setup removes it, and a start with an admin removes
  one left behind. The install lab checks the file's mode, that it holds the
  code the install showed, that the log does not, and that it is gone after
  setup and after an upgrade. Pasted again on a server that has Mohur, the
  install lines change nothing and say how to retry the certificate and how
  to upgrade, without the certificate part on a server with its own.
  App versions: an app gives its version on joining and signing in; it is
  recorded only after the device proves its key and only for that device,
  with the day, at most one write a day, compared as numbers, and never shown to colleagues or partners; a
  missing or older version is asked to update, and a malformed or repeated
  one is refused.
  Several devices, on the server: a link code is stored hashed, taken once
  and only within ten minutes, ends when cancelled or replaced, and is not
  made for a sixth device; only the device that showed it approves, and
  forged, misdirected and replayed approvals, known or removed keys, other
  keys for a spent code, eleven
  shapes of a bad request and every rate limit are refused. A person's
  eleventh computer in a day is refused too, removed ones counted, before a
  code is made for it and again when it is approved, and a New device from the
  admin starts the count anew. A link code
  entered as an invite, or an invite as a link code, is told apart only while
  it works, and is not spent. Limits per
  source count an IPv4 address or an IPv6 /64, give all of a /48 four times
  as much together, hold at most 65,536 sources
  and then refuse a new one, and drop a window once its minute is over. A
  setup, reset or link code, an invite and a browser the admin used are
  counted by themselves, and are let through with that table full and their
  address out of tries. An
  app sign-in challenge keeps nothing on the server and signs in only the
  device it was made for, once, within its minute; failed sign-ins from one
  address, past the 600 a minute that are checked side by side, leave the
  others there signing in, and every
  sign-in that proves no key hears the same, whatever it named. Over
  HTTP/1.1 and HTTP/2, a body that trickles or stops is cut within its
  grace, however large the reads, and an answer nobody takes is cut, while
  a body or an answer that moves steadily goes in full past its grace, and
  a request read in full may wait; a file that trickles in is cut and leaves
  nothing on disk. Connections are limited in all, by source and, for
  IPv6, by /48 once half are open; a refused one is closed at once. Mail
  that apps send or fetch, and partners deliver, is read only while there is
  room for it: one person, or one partner, past their share is told to try
  again while the others go on, partners' mail holds up nobody here, a
  request cut off gives its room back, what found no room comes later, and a
  long inbox comes in parts, each message once and in order. Wrong tries at
  the admin's sign-in stop their own address, and the admin signs in from
  another, or there, from a browser they used before, also while the
  place that everyone shares for a password check is taken. That browser's mark ends with the
  password, and spares neither password nor code. A sign-in that the server
  cannot save, as on a full disk, says so and not that the password is wrong.
  Over TLS 1.2 only the AES-GCM and ChaCha20-Poly1305 ciphers are
  taken, and TLS 1.3 works as before. A server that answers, but not as
  Mohur does, is told apart from one that cannot be reached. A stop
  answers a waiting inbox at once, cuts what outlasts its grace, and waits
  for every request, the work they started and the background work before
  it returns. A federation request whose signature does not check, from a
  stranger or in a partner's name, is refused in the same words before a
  byte of its body is read, whether a connection exists and whoever a file
  is for; a signed one is taken only with the body it named, a file that
  is not the one named leaves nothing on disk, each path takes only the
  body it needs, and a malformed body hash is refused. A sender from before
  0.3.0 still delivers, sends files and reads, with its bodies read
  first and bounded, two large ones at a time; a third waits with 503 while
  small ones and newer senders go. Without a signature that checks, a file
  from one is refused in the same words whomever it is for, also someone who
  left or no one, and whatever bound it is past, and leaves nothing on disk
  and no partner's name in the log. A nonce the server could not write is
  not new. A request to connect makes the server look up only a public
  address on port 443, never a private, reserved or NAT64 one, four at a
  time and 60 a minute; servers on a private network connect by each admin
  adding the other, and a request in a partner's name without its key, or
  from one that asked before, hears what any stranger hears. A list an app
  or a partner sends is refused as soon as it holds more than any Mohur
  sends, before its entries are made, and a partner's answer other than its
  directory is read up to 64 KiB. An app gets keys only for the devices it
  names, never its own, and one-time prekeys are spent within hour budgets
  for each asker, each partner and each person; past them, keys come
  without one. An app asks again for a device whose keys failed only after
  a minute, doubling to an hour; it keeps a one-time prekey its server
  handed out for 63 days, and at most 1,000 such, with ids that go round
  within 1 to 2^24; and a failed top-up stops neither the weekly pair nor
  the mail.
  Each device gets
  and acknowledges only its own mail, from colleagues and partners, with
  files; a person's devices fetch files the person sent; a partner's mail for
  a device no longer listed is dropped. A message that leaves out a device
  of the recipient or of the sender is refused with the device's number and
  nothing of it is taken, also when the device is added while the message
  goes; one left out on purpose is named, and twenty-two malformed asks are
  refused. A removed device is signed out at
  once, loses its mail and is told to delete, by the person, by itself or by
  the admin, and still after its person left; numbers are never given again.
  Removing one takes a signature with the device's own key: none, another
  device's or person's, or one for another number or use is refused, and two
  devices that remove each other at once leave one. A device another one
  removed is told which, the admin sees it for 30 days, and a restore keeps
  it.
  An older partner is told to update and mail for it waits. The sign-in day
  is kept as the day only, and a second sign-in that day writes nothing. A
  first message to someone at a partner that cannot give keys now, because
  it cannot be reached, is busy or runs an older Mohur, waits instead of
  failing. In the app, without servers: pins as a set, what the directory
  adds, drops and brings back, notices, link codes and the number, and odd
  answers; a message the server says left out a device goes again to it too,
  one the app does not take stops no message, and devices that keep changing
  make it wait; a removed device that comes back is told of each time, in one
  line a day, its messages say where they came from, and 31 days after it went none is
  taken. On two running servers, one person on four computers: adding
  with matching numbers, every device getting each message with copies,
  receipts and a file, reads and blocks passed on (a block only to one's own
  other computer, with nothing a server can read), ten odd payloads from
  one's own device, removal erasing at once, a computer added a moment ago
  missing nothing from a colleague, a partner or one's own other computer,
  and spent, cancelled, replaced and foreign codes.
  Releases: CI builds the release on Linux and on Windows and requires the
  same bytes, on both also with a machine's own Go settings in the way: in the
  shell, in the file `go env -w` writes, and in one `GOENV` names, and with a
  Go workspace in the folder above. The workflow that builds a release is held
  to its shape: the tests in a job that can only read, and the one job that can
  write running nothing of the tag but the build script. No setting of
  the machine takes what the build downloads from Go's checksum database. The
  release check accepts a signed release
  that its tag builds and refuses one with no signature, signed by another
  key or for something other than Mohur's releases, with a file changed after
  signing, with an unlisted or a missing file, whose signed list is not what the
  tag builds, or whose `BUILD` is missing, names another tag, commit, Go or
  build script, or holds anything more. The release holds the install script on
  its signed list. The install lines in INSTALL.md are run as pasted against a
  release signed with a test key: a good one reaches the install with exactly its checked files,
  also when each download drops once and is tried again, and in the same
  folder when pasted again from inside it; a changed program or install
  script, another key, denyfirst's key for another purpose, another release's
  or another product's list, a list with a byte-order mark in front or
  carriage returns, a list that names a file twice, not at all, only inside a
  longer name or with a space or a character too many, a list whose version
  has other characters for its dots, an empty list,
  no signature or a missing file prints STOP, removes the download and
  installs nothing; and the key in them must be the one in `.allowed_signers`.
  The install lab runs on x86-64 and on arm64, and `install.sh` refuses a
  program built for the other processor.
  `scripts/check.ps1`, which CI and a contributor both run: 23 faults, one at a
  time in a copy, each stop it with that as the reason, among them one in code
  for Linux, for Windows or for a Mac alone, another version of Go, Node or an
  analysis tool, a page script that does not parse, and a machine with no
  browser for the tests of the pages. Not shown: a package
  with a known weakness, which would have to be fetched. Signing: `release.ps1`, run against a
  stand-in for GitHub with a test key, signs a draft that is what the tag
  builds, even one that carries a signature already. It refuses, and leaves no
  signature from this or an earlier run, for:
  a draft built from other source; a file changed after its list was written;
  a file too many or missing; a list line that is not a hash; a list with a
  byte-order mark in front, which a text comparison would miss; a `BUILD` that
  is missing, not on the list, of another tag, commit, Go or build script, or
  with a line more or a character a terminal would act on; a published
  release; a checkout that is not the tag, or holds a file nobody committed,
  one that git ignores, or a changed one that git was told to say nothing of,
  there from the start or added before the rebuild; a tag a stranger signed;
  a signature `.allowed_signers` does not accept; no release key; a tag that is
  not there; a git that cannot say what is changed; `main` that cannot be
  fetched; a download that broke off; and a signing that fails or leaves
  nothing. Nothing `main` holds
  runs there, and no script of the checkout before it was compared. It runs in
  Windows PowerShell and on Linux. It signs for Mohur alone, and no number up to
  v0.3.0, which servers take only when signed for `file`. A server reads a list
  only when it is signed for the purpose of the release it names: `file` up to
  v0.3.0, Mohur's own after it, never another product's. A signature that
  `ssh-keygen` made for that purpose is read, and every script and page that
  names it says the same.
  Release tags, in a throwaway repository with throwaway keys: taken when
  signed by a key `main` lists, under their own name, on `main`; refused with
  a name that is none (a line break or another script's digits in it), as a
  mere name, unsigned, with a PGP signature, signed by a stranger, by a key
  only the tag's own list holds, by a key listed only for files or taken off
  the list, signed for another release or renamed after signing, on a side
  branch, or when `main` has no list. A pull request's commits are refused
  when one is unsigned, a stranger's, or brings the key it is signed with.
  Before a build, with a stand-in for GitHub: a pull request of this
  repository stops it and forty from forks do not; CI on `main` is waited for,
  and a failed, cancelled or missing run, or one of another commit, branch or
  event, stops it. The publish block in RELEASING.md is run as it stands
  there, in Windows PowerShell: it publishes the signed draft, and stops when
  a file or the signature was replaced, a file was added, removed or changed
  places, or the notes or the signature did not arrive. The statements that
  push a tag are run as they stand there too, a line at a time, with folders in
  GitHub's place: they push from this repository, and push nothing from
  another product's or a fork, to another host or a folder, to another address
  that only a push takes, alone or beside ours, from a folder with no address,
  where GitHub does not answer, or when the tag is not there or not on the
  commit GitHub's `main` is on, whatever the `main` here holds, or has a check
  that is not green. The look at those checks, with the real `gh` and a
  stand-in for GitHub: it says green only when the newest answer of every job
  of CI, CodeQL and the scheduled workflows is, and not when one failed, was
  cut off, still runs, never ran, has said nothing for nine days, or GitHub is
  silent at any of its questions; a red job is forgotten when it passes itself
  on `main`, not when another does or it is skipped. One issue opens, is not
  repeated, says what changed and closes; a stranger's under the same title is
  not taken for it. The two statements that make a tag make one only on the
  commit GitHub's `main` is on and only where that commit's checks are green;
  a fault in the release before it, or a pinned version that is behind, does
  not stop them.
  The nightly look for known vulnerabilities, with stand-ins for GitHub and
  the scanners: it reads `main` with every package of the server and of the
  app, and the newest release, no draft or candidate, from its tag and with
  its own Go; it makes every look also after one that found something; a find,
  a scanner that stops, a release that does not come or a name that is no
  release's ends it as failed; and what reads the code never holds the token.
  Random input, in CI for ten seconds each (`scripts/fuzz.sh`). Any request to
  a server with people and a partner, from a stranger, from a person's app or
  signed by the partner, is answered, never with 500, and the log still does
  not say who writes with whom; what only a signed-in admin can ask is not
  tried. Whatever a partner answers, an app waiting for it hears its own
  server, with no more keys than a person has devices. Of the people a
  partner signs for, only those under its own domain are kept, each device
  once. Names, DNS records, an organization's document, signed fields, lists,
  envelopes and lists of releases are read one way or refused, and the release
  key's signature holds for nothing but what it signed. The run fails when it
  finds no test, when one got no input and when one fails, whose input it
  keeps out of a public log.
  A domain that a URL takes for an IP address, such as 127.1 or 0x7f.1, is
  refused by the server and by the app.
  The weekly look at the pinned versions, with answers of its own: each kind
  of pin behind, withdrawn or given up; a hold before, on and after its day,
  and against another version; pins, holds and answers that cannot be read,
  each of which stops it; and the issue opened, left alone, changed and
  closed, and somebody else's of the same title left alone.
  Backups: a copy is made only after setup and then once a day, while the
  server keeps working, and a copy named after now, from a clock once ahead,
  does not stop them; it checks out only with its own instance key; it
  never replaces a copy, never goes through a link or into a file in the
  folder's place, and is not made when the disk would be left too full; one
  that does not check out, or was cut short, is removed; the newest seven
  stay, for seven days at most, also while no copy can be made and every
  hour while none is due; copies named after now do not count, are shown
  apart and go once they stayed so while the server ran for a day, staying
  while they are the only ones, so a server that starts with its clock
  behind keeps its copies; other files are left alone. The database a
  restore replaces is kept with the copies, as replaced-TIME.db apart from
  the daily copies, even in the second one is made, and restores in one
  second each keep theirs (-2, -3 and on): as a sealed copy that
  restore takes like any other when it is this organization's, else as it
  was, gone seven days on; a link in place of the copies' folder is
  refused. A copy holds no record deleted before it was made, a
  write never waits for one being made (on 64-bit Linux), and the Server
  page never waits for one either. A copy changed
  after the server made it is refused: an invite or a bucket added, a
  person changed, removed or moved, a sequence moved, an older time, or a
  seal made with another key; and one with no seal, a seal cut short, with
  no time, that is not one, that is a bucket, or with more beside it or a
  sequence, is no copy. After an upgrade, a copy with no seal is replaced at
  once. `restore` says when the copy was made, from its seal. Only a whole
  copy of a set-up Mohur database is put back: an empty, random, cut-short
  or damaged file, a damaged meta page, meta pages without a page size, a
  freelist that is damaged, cut short or counts past its pages, a damaged
  root page, a bucket that points past the end of the file, a database
  before setup, a folder and a link are refused, without a crash and without a file left open.
  `mohurd restore` refuses without sudo, while `mohurd` runs, for another
  server's copy and without the instance key, and for a link where the
  database, the files' folder or the copies' folder should be, and then
  changes nothing; it keeps the database it replaces, drops one-time prekeys and keeps files in
  transit in step with the records. What was taken away since the copy stays
  away when the database it replaces can be read: people who left, devices
  removed, invites withdrawn, partners disconnected or no longer chosen,
  spent codes, and device numbers. Without it, numbers move on by 32 and
  the admin resets, and someone only invited after that still counts as one
  who never had a device. A restore undone, or a newer copy put back after an
  older one, also on a new server, brings back who and what was added
  between, also when a clock was wrong, and not who left or what was removed,
  before or after the first restore; the restored server lets those computers
  sign in again. Requests to partners are sent again after a restore, and one
  accepted since connects. Every invite in the copy stops. The install lab checks
  the first copy after a start and its modes, those refusals, a restore on
  the same server, which reads the database it replaces, and one on a new
  server, where the admin is asked for a reset and signs in after it.
  Leaving: the departure is kept only for someone who joined, keeps their user
  name from any new invite, and lists only partners that were connected and
  allowed them; files waiting for them go, as does one still coming in for
  them, and files they sent stay. Only the
  devices they had, each signing with the key it had, are told they were
  removed; a forged
  key is refused as before. Colleagues and those partners get the signed
  departure for 90 days, newest first and bounded; a partner that was not
  allowed them, and a third organization, learn nothing, and get 403 or 404,
  not 410. Keys, messages and files for them are refused with 410, here and
  by a partner, and files also from the partner's cached directory; the
  partner's own words are never shown. Someone between devices still counts
  as joined. A partner's departure is refused when it is forged, signed by
  another key, for another domain, for another address, has devices, or comes
  past the bound. The server signs the departures once and reads and signs
  them again only when one is recorded or its clock went back, and many
  reading at once while people are removed each get a whole, signed list.
  The app takes a departure only with a valid signature and a
  conversation or pin, adds a notice only where there is a conversation,
  keeps earlier messages readable, refuses to send and refuses any
  device for that address certified after they left, even when a server still
  lists them; a goodbye from a computer the app had not seen, certified before
  they left, opens within 31 days, with a line that they added a device, and
  nothing is sent back; a removed app
  writes nothing and stays stopped when opened again.
  Retention: nothing is deleted until an admin chooses; only an admin can
  read or choose, only the times offered and both choices together are
  taken, and an odd stored value keeps everything. The choice reaches the
  organization's own apps at once and no partner's. An app takes only an
  offered time, counts from when a message reached it, so a message dated
  long ago that arrived today stays, and deletes from the day on, not a day
  later; an emptied conversation and anything that old waiting to go out go
  too. It does so as it starts, offline, and after it was removed, without
  asking its server. A removed app is told to delete only when its
  organization chose so when it removed them, whatever it chose later, and
  only once it proves its key; it then keeps no
  conversation, contact, pin, partner, read mark, notice, outbox item,
  session, prekey or private key, and it stays that way when opened again.
  The sweep drops handled reports after 90 days without a new report, keeps
  open ones and those handled since, and an unreadable record does not stop
  it.
- **Sabotage**: each of those checks was switched off in turn and a test
  failed every time, except the sender-domain check on delivery, which the
  device-certificate check already covers. The 17 partner-access and
  change-notice checks, the 13 admin-reset checks, the 10 chosen-only checks,
  the 9 refresh-limit and read-mark checks, the 21 blocking and report checks,
  the 16 checks behind the privacy page's promises, the 27 update checks, the
  20 app-version checks, the 8 release-build and release-check checks, the
  35 automatic-certificate checks, the 10 install-line checks and the 9
  release-signing checks were switched off the same way; each was caught.
  So were 20 checks of the newest release a server knows and of whose list
  it reads, 5 of what the Server page says of it, 18 of who signed a tag or a
  pull request, 16 of what a build waits for, 4 of the publish block, and 3
  more of what `release.ps1` asks before it signs. So were 22 checks of what
  a build takes from its machine and says in `BUILD`, 11 more of what
  `release.ps1` signs, 6 of the release check, 9 of the install lines, 14 of
  the statements that push a tag, 19 of what a release is signed for, and
  47 of the nightly look and the workflow that starts it. So were 103 of the
  weekly look at the pinned versions, 13 of what random input finds, 60 of the
  look at the checks on `main` and of the statements that ask it, and the 19
  stops of `release.ps1`, each by itself.
  For a newer Go than `go.mod` names, `go.mod` was lowered in a
  throwaway copy with a newer Go on the path.
  A sabotage that no longer builds is not counted. The 5 domain-name checks
  and the 10 setup-code and install-folder checks (the file's mode on Linux)
  were switched off the same way, and each was caught.
  The 34 backup and restore checks, and 8 more on Linux (files left open,
  the lock, links, modes, the free room and sudo), were switched off the
  same way, and each was caught.
  The 53 offboarding checks were switched off the same way, and
  each was caught. So were the 51 retention checks, the 33 file checks,
  the 22 receipt checks, the 13 signed-prekey checks and the 39
  retry checks. For several devices, 135 checks on the server, 68 in the
  app, 8 on the admin pages and 9 for keys that wait were switched off the
  same way, and each was caught. So were the 29 delivery checks: waiting
  mail per device, files to every device, held mail and its partners, and
  files in transit; and the 18 invite checks: new invites and renewals,
  partners and New device in one change, withdrawals, and joins whose answer
  was lost; and the 54 restore checks, one of them on Linux: what a restore
  keeps from the database it replaces, what it does without one, invites
  and reset codes from before it, links in the data directory, and device
  numbers past 127; and the 56 checks of what comes back when a restore is
  undone, who is new after one, requests sent again, and copies named after
  now. So were the 30 join-again checks: the server's answer for
  a device it does not know, what the app sets aside and takes back, from
  which organization and under which key, a sign-in still under way meanwhile,
  and what the app says before it deletes anything.

## Tried in the lab

- Several devices, on 11 December 2026: two organizations on separate
  virtual machines were taken from v0.1.6 to the code of v0.2.0, with
  two computers on each side. The added computers showed the same number;
  messages reached every device and showed as sent on the sender's other
  one; partners saw that a device was added; one admin saw two devices with
  their sign-in day and removed one, and a person removed their own second
  computer. A message to a third organization still on v0.1.6 waited and
  went, and arrived, once that organization was updated.
- The upgrade from v0.2.0, on 27 December 2026: three organizations on one
  virtual machine, on the server and the app as released in v0.2.0. One got
  the code of v0.3.0 while mail, a file, invites, a partner's request and a
  report waited in it, then a second one; the third stayed. The program was
  put in place by hand, as `mohurd upgrade` takes signed releases only.
  Everything was kept and what waited arrived. Apps of both releases wrote to
  each other on servers of both, joined with invites from before and added
  each other's computers; an app updated before its server went on too. A
  profile made in the window of app 0.2.0 opened in the new one with its
  whole conversation. The copy v0.2.0 had made was refused and changed
  nothing, and the first one the new server made was restored.
- v0.3.0 as released, the same day: one virtual machine got v0.2.0 and
  another v0.1.6, each with the install lines of that release, and two people
  on each wrote to each other with the app of that time. **Check now** showed
  v0.3.0 on both, and `sudo mohurd upgrade` took each straight to it. What
  ran then was the published file. The admins signed in as before, the
  organizations' keys and people were the same, and what had waited arrived.
  The app 0.1.6 was asked to update, and app 0.3.0 opened the conversations
  of both older ones. Then the two organizations connected and wrote to each
  other. The install lines of v0.3.0 put it on one of the machines anew, and
  pasted again they changed nothing. The certificates were the lab's own, not
  from Let's Encrypt.
- The upgrade from v0.3.0, on 30 December 2026: three organizations on one
  virtual machine, on the released program, with the app of that release. One
  got the code of v0.4.0 while mail, a file, invites, a partner's request, a
  report and a message typed while its server was down waited, then a second
  one; the third stayed. The program was put in place by hand, as before.
  Everything was kept, and what waited arrived once. Apps and servers of both
  releases wrote to each other, and partners of both asked, accepted, declined,
  cancelled, disconnected and connected again, also when both asked at once.
  v0.3.0 refused the data that the new server had opened and changed nothing.
  The copy that v0.3.0 had made was put back; whoever had joined since was gone
  then, and there again, without a new invite, once that was undone. A copy cut
  short was refused. A profile made in the window of app 0.3.0 opened in the new
  one with its whole conversation.
- v0.4.0 as released, on 1 January 2027: one virtual machine got v0.3.0 and
  another v0.2.0, each with the install lines of that release, and two people
  on each wrote to each other with the app of that time. On the first **Check
  now** showed v0.4.0, and `sudo mohurd upgrade` took it there. On the second
  both said that the release list does not verify, and not to update, and
  changed nothing; the lines for an upgrade by hand took it straight to v0.4.0.
  What ran then was the published file. The admins signed in as before, the
  organizations' keys and people were the same, and what had waited arrived in
  the apps of before. App 0.4.0 opened the conversations of both older ones.
  Then the two organizations connected and wrote to each other. The install
  lines of v0.4.0 put it on one of the machines anew, and pasted again they
  changed nothing. The certificates were the lab's own, not from Let's Encrypt.
  The servers that these machines had before were put back and upgraded too.
  There `sudo mohurd upgrade` said at first that GitHub could not be reached:
  the name server there answers some questions only after seven to twelve
  seconds. Nothing was changed, and run again it went through.
- The upgrade's tries, after v0.4.0, on 1 January 2027, on the same machines:
  with a name server that stayed silent the command asked three times, named
  it and changed nothing, in 40 seconds; with one that came back meanwhile it
  went on by itself and installed the release. Nothing was changed either when
  the name server refused, when it gave a private address, and after Ctrl+C.

## Tried on real servers

- Two organizations on two separate machines with real domains, both on
  v0.1.4 as released. Each got its certificate from Let's Encrypt and its
  domain record checks out. Their admins compared keys and connected them
  as partners, and a person in each wrote to the other from the desktop app
  0.1.4, run from source. A file sent from one opened in the other.
- One of the two has run the releases since v0.1.0. `sudo mohurd upgrade`
  took it from v0.1.0 to v0.1.1 and from v0.1.3 to v0.1.4, keeping its
  certificate and data, and after the second it made its first daily copy.
- Several devices, on 11 December 2026: `sudo mohurd upgrade` took both from
  v0.1.6 to v0.2.0, keeping their certificates and data, and the apps updated
  to 0.2.0 kept their conversations. A person in each added a second computer
  from the one they had, with the code and the matching number, and no admin
  was asked. Messages reached both computers on the other side, and the
  admin saw the person's two devices on the People page. Then one admin
  removed an added computer and the other person removed theirs, and both
  removed apps deleted their keys and conversations.
- On 27 December 2026 `sudo mohurd upgrade` took both from v0.2.0 to v0.3.0,
  and on 1 January 2027 from v0.3.0 to v0.4.0. Each time their public pages
  answered afterwards, with their certificates and the new version.

## Not yet

- A proxy in front of the server.
- A Microsoft Store listing. The Windows package (MSIX) builds and installs;
  see [packaging/windows](../packaging/windows/README.md). Updates will come
  from the Store. Still needed: the privacy page and terms on denyfirst's
  website, the identity that Partner Center gives, and a test organization for
  Microsoft's testers.
- Mobile apps, groups, and copying conversation history to a new device.
- Independent security review.
