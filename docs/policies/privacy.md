# Mohur privacy

Last changed 2 January 2027.

Mohur lets people at organizations that each run their own server write to each other, end to end encrypted. It is two programs: the Mohur app for Windows, and the Mohur server, `mohurd`, which each organization runs for itself. denyfirst writes both and publishes them as free software under the AGPL-3.0. denyfirst runs no Mohur server for you.

denyfirst's own promises hold for Mohur as for everything it publishes. They are at [denyfirst.dev/privacy](https://denyfirst.dev/privacy). This page adds Mohur's own, which only narrow them, and says what each part keeps.

## Who holds what

- **Your organization** runs the server you joined. Its admin decides who is on it and whom you may write to, and your organization answers for what that server keeps. To see, correct or delete what it holds about you, ask your organization's admin.
- **Partner organizations** that your admin connected run their own servers. They receive what is needed to deliver your messages to their people, and nothing more.
- **denyfirst** writes the software. It receives nothing from your app or from your organization's server.
- **Microsoft** delivers the app through the Microsoft Store, under its own privacy statement.
- **GitHub** hosts the server's releases. It sees a server's address when that server looks for or downloads a release.

## What Mohur promises

Each promise says how you can check it instead of believing it.

### Servers carry only ciphertext

Messages and files are encrypted on the sender's computer with the libsignal library, unchanged, and opened only on the recipient's. No server holds message text, file contents, file names or the keys to them.

**How you check it.** The source is public. The app's end-to-end test runs two real servers, then searches their databases, stored files and logs for the message text, a file's name and its bytes, and fails if it finds any. ID: `mohur-servers-carry-only-ciphertext`.

### The app talks only to your organization's server

Apart from looking up your organization's and your partners' domains in DNS, the app connects to your organization's server and to nothing else: not to denyfirst, not to Microsoft, and not to any update or crash service.

**How you check it.** Every connection the app makes is in `client/src/core/net.mjs`, to the server named in your organization's verified record. The window itself may not connect anywhere: its content security policy says `connect-src 'none'`. ID: `mohur-talks-only-to-your-server`.

### Reports carry no messages

A report goes only to your own organization's admin. It holds who sent it, whom it is about, a reason and the note you write. It never holds a message, the note is stored encrypted, and partners are not told.

**How you check it.** The server's tests `TestReportsReachOnlyTheReportersAdmin` and `TestReportNotesAreSealedAndReportsCapped`, and the app's report test. ID: `mohur-reports-carry-no-messages`.

### Blocking stays on your computers

Blocking someone changes only your own apps. Neither that person nor any server is told. If you use Mohur on more than one computer, your app tells your other ones in an end-to-end encrypted message, which your server sees only as something passing between your computers.

**How you check it.** The app's end-to-end tests fail if blocking or unblocking on a single computer sends any request, or if blocking on one of two computers sends anything but an encrypted message to the other. ID: `mohur-blocking-stays-on-your-computer`.

### Mohur sends no crash report

If Mohur or its window crashes, Mohur writes the crash report on your computer only and never sends it. After a crash of the window it deletes the report right away; after a crash of Mohur itself, the next time it starts.

Windows has crash reports of its own. A few kinds of crash end a program at once, before it can catch them, and Windows handles those itself. Its report can hold a small part of Mohur's memory at that moment, which may include parts of open messages. What Windows sends to Microsoft follows your Windows settings, under **Privacy & security**, then **Diagnostics & feedback**.

**How you check it.** `client/src/main.mjs` starts the crash reporter with uploading turned off and deletes what it wrote; the app's tests check both. ID: `mohur-crashes-stay-on-your-computer`.

### Mail does not wait for ever

A server keeps an encrypted message until the recipient's app collects it, and at most 30 days. When the recipient's server cannot be reached, the sender's server keeps the message until it can, and the 30 days count from when the sender's server took it, on both servers together. A server keeps an encrypted file at most 30 days, and a message that names a file waits no longer than the file.

**How you check it.** The store's tests `TestMailAndFilesGoAfterThirtyDays` and `TestHeldMailKeepsItsOrderAndItsTime`, and the server's test `TestMailWaitsThirtyDaysInAll`. ID: `mohur-mail-goes-after-30-days`.

### The server looks for updates only when asked, and installs nothing by itself

The server asks GitHub for the latest release list only when an admin presses Check now, or once a day if an admin turns that on. The request carries nothing about your organization. A newer release is shown to the admin, and installed only when the server's operator runs `mohurd upgrade`, which checks denyfirst's signature and the file's hash first.

**How you check it.** The tests `TestTheDailyUpdateCheckIsOffUntilChosen`, `TestTheDailyCheckRunsOnlyWhileItIsOn` and `TestUpgradeRefusesAnythingItCannotVerify`. ID: `mohur-updates-only-when-asked`.

## On your computer

- The app keeps your keys, your conversations, how far you have read them and whom you blocked in one encrypted file. Its key is protected by Windows for your Windows account.
- Your organization may choose that the app deletes messages after a time: a year, 180, 90, 30 or 7 days after a message reached your computer, or after you wrote it. Messages that old still waiting to go out are deleted too. Every conversation then says how long messages stay. Your partners' people keep theirs as their own organization chooses.
- You can delete any message or file from all of your own computers. The person you wrote with keeps theirs and is not told. So that it does not come back, the app keeps for up to 31 days which message it was, with whom and when you deleted it, and nothing of what it said. One of your computers that stays off for more than 30 days, or has an older Mohur, keeps the message. Files you saved stay where you saved them.
- A file someone sends you stays encrypted on your organization's server for 30 days, and you can save it until then. A file you send stays encrypted in the app's folder on your computer for 30 days, so that you can save it again from the conversation; it goes sooner if its message does. Mohur keeps no copy of the files you save.
- File names are shown without invisible and direction characters, so a name cannot pretend to be another kind of file. The icon for each file comes from its name alone; the app asks neither Windows nor the internet about it.
- Files you save are marked as coming from the internet, as your browser marks what you download, so that Windows and Office take care when you open them. The mark says nothing about who sent the file.
- If this computer is removed from your account, by you, or by your admin, alone or with all your others for a new invite, the app deletes your conversations, contacts, keys and the copies of files you sent the next time it connects. When it was removed from another of your computers, which could be a stolen one, it deletes the keys then, hides the rest and deletes that 7 days later, or the next time it opens after that, unless you join again on it before.
- If your organization removes you, the app says so and stops. Your conversations stay in the encrypted file on your computer, unless your organization chose, when it removed you, that your app deletes them: then the app deletes your conversations, contacts, keys and the copies of files you sent the next time it connects, and says so.
- When a message reaches you, your app tells the sender's app; when you look at the conversation, it tells which of their messages you have now seen, and when. Neither goes to someone you blocked or who left. These receipts are end-to-end encrypted like messages: servers see only that something passed between you.
- Uninstalling Mohur removes the app. The encrypted file and the encrypted copies of files you sent may remain in your AppData folder, under Mohur, until you delete them.

## What the app sends

- **To your organization's server, when you join or add this computer to your account:** the invite or the code, this computer's name (your admin and your other devices see it as the device name), your public keys and the app's version number.
- **To your organization's server, after that:** encrypted messages, files, and delivery and read receipts; for your other computers, if you have any, what you read, what you delete and whom you block, encrypted the same way; requests for your contacts and their public keys, and to list, add or remove your computers; the reports you choose to send, and the app's version number each time it signs in.
- **To the DNS servers your computer uses:** the names it looks up, which are your organization's and your partners' domains.

## What your organization's server keeps

- About you: your user name and display name, which your admin gives you, and for each of your devices: its number and name, when it was added and from which of your devices, the version of the Mohur app on it, the day it last signed in (the date in UTC, not the time), its public keys and its certificate. For each device removed from your account, up to the newest 100: its number, its public sign-in key and when it was removed, so that it can be told; and, when another of your devices removed it, which one, and both names until you leave. The times at which you last added computers with a code, up to ten, so that no one at a computer you left unlocked can add many.
- Until your invite would end: whom it is for, which of your devices joined with it, and the invite itself only as a hash. For a computer that asks to be added to your account: its name and public keys, until it first signs in, or for at most twenty minutes if you do not add it.
- Encrypted messages and files that wait for you, or that you sent and that wait for someone else, with their sender, recipient, time and size, and for a message the device on each side.
- The reports you send, and those others here send about you, until 90 days after your admin handled them, also when you have left by then.
- About the admin: their user name, when they were added, their password only as a salted hash, their authenticator secret, their unused recovery codes only as hashes, how many wrong codes were just entered, and whether they chose light or dark. The browser they sign in with keeps two cookies of that server: one for the open session, and one for 180 days that marks it as a browser they signed in from, so that the wrong tries of others do not keep them out.
- The partners your admin connected, and those of their people you may write to.
- How long your organization's apps keep messages, and whether a removed person's app deletes them, as your admin chose.
- A log of events, such as a device joining, a person being removed or a report arriving, with user names. It holds no message content and not who writes with whom. It holds the IP address of someone who connects in two cases only: where an admin sets up the server, signs in or changes their own sign-in, or someone tries to, and where the server turns connections away because one network, or all together, hold too many. Your organization decides how long the log is kept.
- If you leave, once your admin removes you: your devices' certificates, names and other keys, and everything waiting for you, are deleted. The server keeps, for good, your user name, your display name, the day you left, which admin removed you, which partners you could write with then and whether your app was to delete your conversations, so that your user name is never given to anyone else and no one is taken for you. It also keeps, for good, the number and public sign-in key of each device you had, and for one removed before you left, the day and which of your devices removed it, so that each of them, and nothing else, can be told.
- A copy of its database each day, of which it keeps the newest seven. Something deleted from the server stays in those copies for up to seven days, also while no new copy can be made. When an admin puts a copy back, the database it replaces is kept with the copies, for seven days too, and of someone who joined after that copy was made the server keeps their user name, how many devices they had, and what it keeps of a device removed from their account. Encrypted files waiting to be collected are kept beside the database, not in the copies.
- In memory only: the IP addresses of open connections, and of recent requests for at most eleven minutes, to limit how often and how much anyone may call.

The server sees who writes to whom, when, and how large each message is. It never sees what is written. Your organization's admin sees the People, Partners and Reports pages. In the database, the organization's key, the admins' authenticator secrets and report notes are sealed with a key kept in a separate file, so a copy of the database alone does not reveal them.

Your admin can remove one of your devices, or all of them with a new invite, so that you, or someone else, can join again as you. A device added to your account shows on your other devices and in the conversations of everyone you write with, a removed device that comes back shows there too, and a new invite shows them that your devices changed, so none of it happens unnoticed. A new device starts empty. The ones your admin removed delete the messages they hold, as said under On your computer, so a new invite does not bring earlier messages along. The people you wrote with keep theirs.

## Updates

- The Microsoft Store updates the app; see below. If your organization's server needs a newer app than yours, the app says so and asks you to update it.
- The server looks for a newer release only as the promise above says. GitHub sees the server's address when it asks, and again when `mohurd upgrade` downloads a release.

## What a partner's server receives

Only if your admin lets you write with that partner: your address, your display name, your devices' public keys and certificates, which say when each device was added, and the encrypted messages and files you send to their people, with sender, recipient, time and size, and for a message the device on each side. If you leave, those partners receive a note, signed by your organization, with your address, display name and the day you left; for 90 days they tell it to their people's apps, and an app that was told shows it in its conversation with you from then on. A partner never hears of your reports, whom you block, which version of the app you use or when your devices last signed in. What a partner's server keeps is up to that organization.

## Microsoft Store

- You install and update Mohur through the Microsoft Store, under Microsoft's privacy statement: [privacy.microsoft.com](https://privacy.microsoft.com/privacystatement). Mohur has no update code of its own; the Store updates it as its settings say.
- As Mohur's publisher, denyfirst sees in Microsoft Partner Center what Microsoft shows every publisher: totals of installs by country, summaries of use, the ratings and reviews people publish, and crash summaries from computers that share optional diagnostic data with Microsoft. These are totals; they do not tell us who you are. Mohur catches most of its own crashes, so the summaries hold only the few that Windows handles itself.

## Our test organization

So that Microsoft's testers can try Mohur, denyfirst runs one Mohur organization on a server it rents in Germany. It holds only test people that we create, and keeps what any Mohur server keeps, as above. It is not for real conversations and is not offered to anyone else.

## Your rights

What your organization's server holds about you is your organization's responsibility, under the data protection law that applies to it, such as the GDPR. Ask its admin. denyfirst holds nothing about you from Mohur. If you write to us, what we keep is on [denyfirst.dev/privacy](https://denyfirst.dev/privacy).

## Contact

- About data on your organization's server: your organization's admin.
- About Mohur itself: hello@denyfirst.dev.
- Security problems: the address in [denyfirst.dev/.well-known/security.txt](https://denyfirst.dev/.well-known/security.txt).

## Changes

This page lives in Mohur's public repository, and every change to it is in [its history](https://github.com/denyfirst/mohur/commits/main/docs/policies/privacy.md).
