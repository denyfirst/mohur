# Deleting messages and files

Decided on 2 January 2027. **Delete for me** is built, and
[ARCHITECTURE.md](../ARCHITECTURE.md) says how it works. Nothing else here is
built yet. Once it is, ARCHITECTURE.md takes over what this document decides.

## Before

No one could delete a message or a file in Mohur. Only time did, when an
organization chose how long its apps keep messages, or an erase, when it
removed a person. A file sent to the wrong person stayed where it went.

## What is added

Two ways to delete one message or one file:

- **Delete for me** takes it off all of one's own computers. The other person
  keeps theirs and is not told. Anyone can do it, with any message, at any
  time.
- **Delete for everyone** also takes a message one sent off the other person's
  computers, and a file off the servers. It is there for 24 hours after the
  message was sent, when the organization turned it on, and for someone at a
  partner when both organizations did.

## What it can and cannot promise

- A file not saved yet is really gone once the servers deleted it: no app, not
  even an old or a changed one, can get it then.
- A text is deleted by the other person's app. Their app does it when it next
  connects. An app changed by its owner can refuse.
- What was read, copied, photographed or saved before stays with whoever did
  it. The app says so before it deletes.

So the app never says "deleted" of the other side before the other side's
apps said it.

## Decisions

### 1. One choice for each organization, off until its admin turns it on

The Server page gets one more choice beside how long messages are kept:

> **People can delete for everyone what they sent, within 24 hours.**
> This works both ways: who sent your people a message can then delete it from
> your people's computers too.

It decides both what an organization's own people may ask and what its own apps
do when someone else asks. This keeps the rule that stands for retention: an
organization decides about its own apps and nobody else's. An organization that
must keep what it received leaves it off, and no partner can change that.

It is off until chosen, also after an upgrade, as both retention choices are.
An update must not begin to take messages off people's computers because
someone else asked. The event log records each change.

Between two organizations it works only when both turned it on. A server tells
its partners its own choice along with its list of people, in a header, so that
an older server still reads the list. A partner that says nothing, as an older
Mohur, counts as off. The app then offers only **Delete for me**, and says why.

**Delete for me** has no switch. The messages are on the person's own
computers, where no server could hold them to it.

### 2. Twenty-four hours, checked on both sides

The sender's app offers it for 24 hours after the message was sent. The
recipient's side checks for itself, as a changed app could ask for what is a
year old: it refuses what reached its server more than three days after the
message did. The days between are for a request that waited, as when the sender
was offline or the other server was off over a weekend. One that waited longer
comes too late, and the sender sees that nobody confirmed it.

Both times come from one clock, that of the recipient's own server, which
stamps whatever it takes in. So neither the sender, nor their server, nor a
wrong clock on a computer can stretch the time. For this the app keeps, with
each message it receives, when its server took it. For a message from before
the update it goes by when the message reached the computer.

The time is not a choice of the admin's. One more number on the page helps few
and has to be explained to all.

### 3. The request is a message like any other

It is encrypted for each of the other person's devices and each of one's own,
and goes the way messages go: in order, through the outbox, and through a
partner that is away. It names the message by its id. Servers cannot tell it
from another short message. There is no new cryptography.

An app takes it only

- from the person who sent the message, for a message of theirs, in the
  conversation with them;
- from a device that person has now. A device that was removed may be a stolen
  one, so it deletes nothing, as it unblocks no one. Nor does someone who left;
- from someone who is not blocked. Otherwise who harassed someone could take
  back what shows it.

What one's own devices pass on for **Delete for me** is taken only from one's
own devices, and not from one that was removed.

### 4. A line stays where a message was deleted for everyone

"Aylin deleted this message", or "this file", stands in its place, with its
time. Nothing of what it said stays: no text, no file name, no size. A message
that vanished without a word would let someone change what a conversation seems
to have been. The line goes with its time, as messages do, and can be deleted
for oneself.

**Delete for me** leaves no line. The person knows what they did.

A message deleted unread no longer counts as unread, and gets no read receipt.

### 5. The other side's apps say when they did it

Each of the other person's devices answers, encrypted as a receipt is. The
sender sees one of two things under their own line:

- "Asked. Aylin's computers have not confirmed it."
- "Deleted from Aylin's computers too.", once every device Aylin has now did.

An app that refused says nothing, so the sender does not learn that they are
blocked: it looks the same as a computer that is switched off.

### 6. A file is deleted from the servers at once

For a file the sender's app also tells its server to delete it.

- The server does so only for the person who sent it, within the same three
  days, and only while its own choice is on.
- If the file still waits there for a partner, its message goes with it and
  never leaves.
- If the partner has it, the server asks the partner's to delete it, in a
  request signed as all others are. The partner's server takes it only from the
  organization the file came from, for that sender and that recipient, within
  those three days and only while its own choice is on. It is asked again until
  it answers, or the three days are over.
- The daily copies of the database never held files, so none is left there.

The encrypted copy in the sender's app goes with the message, on each of their
computers.

Files are where a mistake hurts most, and here the promise does not depend on
the other person's app.

### 7. A request may come before its message

A large file can still be on its way when the request passes it, or the request
comes from another of the sender's computers. The app then keeps the id for 31
days, as long as mail can be on its way at all, and the message is deleted as it
comes. It keeps at most 200 such ids of one person and 2,000 of one
organization, and none of someone it does not know, so no one fills a vault
with them.

### 8. A message that has not gone yet is taken back

One that waits in the outbox and was never tried is removed there, and nobody
hears of it. One that was tried may have arrived although no answer came back,
so the request goes too. If it never arrived, the other side shows nothing.

## In the window

- A small bin stands beside a message while the pointer is on it or it has the
  focus. A right click and the Delete key do the same. The arrow keys move from
  message to message, so the keyboard needs one stop for the whole
  conversation, not one for each message.
- One question follows, with the message it is about, two buttons and Cancel.
  Cancel has the focus. Each button says what it does and what stays.
- When **Delete for everyone** is not there, one line says why: the 24 hours
  are over, one's own organization or the partner did not turn it on, or the
  person cannot be written to now.

## What servers learn

- Of a text: nothing new.
- Of a file: that its sender deleted it, and when. They know already who sent it
  to whom. The privacy page will say so.

The log of the server says nothing of who deleted what.

## Not in this step

- Changing a message after it was sent.
- Deleting a whole conversation, or several messages at once.
- Removing a text that still waits on a server. The request lies right behind
  it in the same queue, and an app opens both together. Taking it out would
  tell servers which message was deleted, and gain little.
- Other times than 24 hours.

## Risk that stays

- Someone can send an insult and delete it. The line stays and a report can
  still be sent, but the words are gone unless the person copied them. An
  organization that fears this more than a mistaken message leaves the choice
  off.
- Servers do not know who is blocked. So a file from someone who is blocked now
  can still be deleted by them from the servers, if it was not saved. Its
  message stays.
- Whoever holds a person's unlocked computer can delete what that person sent
  in the last day. They can already write in that person's name, and removing
  the device ends both.
- Deleted text may still be in an older copy of the encrypted vault, such as
  one Windows made. It opens only for that Windows user. This is so today for
  messages whose time is over.

## Parts

Each is a pull request of its own, with tests for what works, what is refused,
what is malformed and what is abused. Nothing is released before the last.

1. **Delete for me**: the app, all of a person's computers, the window. Built.
2. **The servers**: what a server tells its partners, deleting a file here and
   at a partner, and asking again.
3. **Delete for everyone**: the choice on the Server page, the app, the answer
   of the other side, the window, the privacy page.
4. **A trial** on the lab servers: two organizations, two computers each, one of
   them on v0.4.0, one away for a while.
