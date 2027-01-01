# Install

Mohur runs on a Linux server with systemd, such as Ubuntu 24.04, on x86-64 or
arm64.

## You need

Do these before the install lines below. Mohur asks Let's Encrypt for its
certificate as soon as it starts, and its page opens in a browser only once
the name points at the server and port 443 reaches it.

- A name for the server under your domain, such as `mohur.example.com`,
  pointing at the server's public address: an `A` record, and `AAAA` for
  IPv6. Most DNS providers add your domain to the name themselves; there, type
  only the part before it, such as `mohur` where the provider manages
  `example.com`. If the record reads back with your domain twice, type the
  shorter form.
- Port 443 free for Mohur: no other program on the server may use it, such as
  a web server. `sudo ss -Htlnp 'sport = :443'` prints nothing when it is
  free; otherwise see [When port 443 is taken](#when-port-443-is-taken).
- Port 443 open to the internet for TCP, from every address: Let's Encrypt
  checks the name from several places. Open it in every firewall in front of
  the server:
  - the hosting provider's, in its console, if it has one: such as a Hetzner
    Cloud Firewall, an AWS security group or a DigitalOcean Cloud Firewall.
    If it has outbound rules as well, everything they do not name is blocked:
    allow outbound TCP 443 (Let's Encrypt, partners' servers, the release
    check) and DNS, port 53 over UDP and TCP.
  - the server's own: with ufw, `sudo ufw allow 443/tcp`; with firewalld,
    `sudo firewall-cmd --permanent --add-service=https` and
    `sudo firewall-cmd --reload`; with nftables, two steps:
    - open it now:

      ```sh
      sudo nft insert rule inet filter input tcp dport 443 accept
      ```

      Debian's and Ubuntu's file names the table `inet filter` and the chain
      `input`; use the names in yours.
    - keep it after a restart: write `tcp dport 443 accept` in the input chain
      of `/etc/nftables.conf`, above any rule that drops, and check the file
      with `sudo nft -c -f /etc/nftables.conf`, which changes nothing.

    Do not reload nftables on a server that also runs Docker. A file that
    starts with `flush ruleset`, as Debian's and Ubuntu's do, removes Docker's
    rules too, and its published ports stop working until Docker restarts.
- Nothing more for the certificate: Mohur gets one from Let's Encrypt for that
  name and renews it by itself, which accepts the
  [Let's Encrypt Subscriber Agreement](https://letsencrypt.org/repository/).
  A certificate of your own can be used instead; see the options below.
- If your domain has a CAA record (most have none), it has to let Let's
  Encrypt issue to Mohur: `letsencrypt.org` with no `accounturi`, and
  `tls-alpn-01` if it sets `validationmethods`. A CAA record on the server's
  name overrides those of the domains above it, so a stricter one on the
  domain can stay:
  `mohur.example.com. CAA 0 issue "letsencrypt.org; validationmethods=tls-alpn-01"`.
- `curl` and `ssh-keygen` on the server, which Ubuntu has.
- The server's clock kept right. Mohur servers refuse each other's requests
  when their clocks differ by more than five minutes; time zones do not
  matter. `timedatectl` should say `System clock synchronized: yes`; if it
  does not, `sudo timedatectl set-ntp true` turns time synchronisation on.
  On a virtual machine, check again after it was paused or restored: its
  clock can be left behind.
- Room on the disk for the files people send, each kept up to 30 days. One
  person may have 5 GB of files waiting, and one partner's people 20 GB
  together. Mohur takes no file that would leave less than 2 GB free, so
  messages and backups go on; the log says when it refuses one.

## Install

On the server, as a user who may use `sudo`, paste these lines. Change only
the first two, and leave the rest as it is:

- `V`: the newest release's name on the
  [releases page](https://github.com/denyfirst/mohur/releases), as written
  there, with its `v`.
- `SERVER`: the server's name from above, under your own domain.
  `example.com` here is only a placeholder.

<!-- scripts/install-lines-test.sh runs these lines as they are here. -->
```sh
V=vX.Y.Z
SERVER=mohur.example.com
A=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
mkdir -p ~/"mohur-${V}" && cd ~/"mohur-${V}"
for f in "mohurd_${V}_linux_${A}" install.sh SHA256SUMS SHA256SUMS.sig; do for try in 1 2 3; do curl -fsSLO "https://github.com/denyfirst/mohur/releases/download/${V}/${f}" && break; sleep 2; done; done
echo 'releases@denyfirst.dev namespaces="mohur-release@denyfirst.dev" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDD7Ie9zRf76RynH052/Abkv5k2nzosQd2DihyQMixVR' > allowed_signers
ssh-keygen -Y verify -f allowed_signers -I releases@denyfirst.dev -n mohur-release@denyfirst.dev -s SHA256SUMS.sig < SHA256SUMS && awk -v f="mohurd_${V}_linux_${A}" 'length($1) == 64 && $1 !~ /[^0-9a-f]/ && $0 == $1 "  " $2 { n[$2]++ } END { exit !(n[f] == 1 && n["install.sh"] == 1) }' SHA256SUMS && sha256sum --ignore-missing -c SHA256SUMS && test -f install.sh && test -f "mohurd_${V}_linux_${A}" || { rm -f "mohurd_${V}_linux_${A}" install.sh; echo 'STOP: the download failed or did not verify, and was removed'; }
rm -f allowed_signers SHA256SUMS SHA256SUMS.sig
sudo sh install.sh --binary="mohurd_${V}_linux_${A}" --server="${SERVER}"
```

The check has to print `Good "mohur-release@denyfirst.dev" signature for
releases@denyfirst.dev with ED25519 key
SHA256:ut6bginhZ4lZINMSXNDv3vJ6fyvmDHhtnoBJH0/Nr9Y`, then `install.sh: OK` and
`mohurd_…: OK`. Otherwise it prints `STOP` and removes what it downloaded, so
the last line has nothing to install. Each line is safe to paste on its own:
one runs whether or not the one before it worked.

Each file is tried up to three times, so a dropped connection is not the end:
a `curl:` error above a good check is a try that was repeated. `STOP` with
`curl:` errors above it means a download kept failing, or `V` names no
release; check `V` and paste the lines again.
`STOP` without them means a file is not what the release's signed list says,
or that `V` is v0.3.0 or older. Those were signed in another way, which
[the page of v0.3.0](https://github.com/denyfirst/mohur/blob/v0.3.0/docs/INSTALL.md)
checks.

The key is written out rather than fetched: a key fetched from GitHub comes
from the same place as the release, and whoever could replace one could
replace the other. It is the key in [.allowed_signers](../.allowed_signers).
The release is named rather than taken from GitHub's *latest* for the same
reason: a signature says who made a release, not that it is the newest, so a
redirect to an older release would pass it. The `awk` checks that the signed
list names this release's program and `install.sh`, each exactly once, on a
line of its own that `sha256sum` reads, so neither file can reach `sudo`
unchecked: `sha256sum --ignore-missing` says nothing about a file the list does
not name.

The last line starts Mohur, says whether the certificate came, and prints a
one-time setup code. Open the server's name in a browser, such as
`https://mohur.example.com/`, enter the code, and follow the page: your
organization, your admin account and an authenticator app. Then the Domain
page shows the one DNS record to add. Until setup is done,
`sudo cat /var/lib/mohur/setup-code` shows the code again. A code works for
24 hours, then the server puts a new one in its place. It is never
written to the log. Log lines can be shared when asking for help, once user
names and IP addresses are taken out of them. Nothing in the `~/mohur-V`
folder is needed afterwards.

Without a certificate yet, the install says why in plain words: for example,
that the name does not point at the server, or that Let's Encrypt could not
connect on port 443. Mohur tries again by itself after 2, 5 and 15 minutes,
after 1 and 3 hours, then every 6 hours, and `journalctl -u mohurd` shows
`certificate ready` once it has one. Let's Encrypt allows five failed checks
of a name an hour; Mohur stays under that, and waits as long as Let's Encrypt
asks when a limit is reached. Once the cause is fixed,
`sudo systemctl restart mohurd` asks again at once. Pasting the install lines
again changes nothing on a server that has Mohur, and says so.

Mohur renews the certificate by itself, from 30 days before its end. When that
fails for a day, the admin's overview says so, and the Server page says why
and what to do.

Mohur answers on port 443 itself. A proxy in front of it is not supported yet;
see [When port 443 is taken](#when-port-443-is-taken).

To build `mohurd` yourself instead, `scripts/release-build.ps1` builds the
same bytes from the release's tag (see [RELEASING.md](RELEASING.md)). A public
workflow, Reproduce, rebuilds every release that way and checks it.

Options, added to the last line, at first install only:

| Option | When |
|---|---|
| `--tls-cert=FILE --tls-key=FILE` | A certificate of your own and its key, as PEM files, instead of one from Let's Encrypt. They are copied to `/etc/mohur/tls/`, and Mohur reads them again within a minute after they change there, so whatever renews the certificate must copy the new files there, readable by the group `mohur`. The admin's Server page says when they cannot be used, and from 14 days before the end that a new one is needed. |
| `--listen=ADDR` | Another address or port than `:443`. Let's Encrypt still connects to port 443, which must reach it. |
| `--resolver=HOST:PORT` | Partners must be looked up through a private DNS server |
| `--extra-ca=FILE` | Partners use certificates from a private authority |
| `--allow-private-partners` | Partner servers are on private addresses, as in a lab. Each admin adds the other: a request to connect alone never makes a server look at a private address, so the first request waits until the other admin adds its sender. |

## When port 443 is taken

If another program on the server already uses port 443, Mohur cannot start,
and `journalctl -u mohurd` says `bind: address already in use`.
`sudo ss -Htlnp 'sport = :443'` names the program. Two ways work:

- A server of its own for Mohur. This is the simplest.
- A second public address on the same server, from the hosting provider. The
  name gets only an `A` record, for the second address, and the last install
  line gets `--listen=ADDRESS:443` with that address. The other program must listen only on
  the first address: one that listens on every address, as most web servers
  do by default, holds port 443 on the second one too.

Another port does not work with a certificate from Let's Encrypt, which checks
the name on port 443 only. With a certificate of your own, a server name with
another port, such as `mohur.example.com:8443`, connects only with partners
whose admin adds it: another Mohur checks a request to connect at port 443
only, so its own requests wait until the other admin adds it.

## What it sets up

| Path | What |
|---|---|
| `/usr/local/bin/mohurd` | The program |
| `/etc/mohur/instance.key` | The key that seals the organization key and the certificate in the database |
| `/etc/mohur/tls/` | Only with `--tls-cert`: your certificate and key |
| `/etc/mohur/mohurd.conf` | The options above |
| `/var/lib/mohur/` | The database and encrypted files in transit; until setup is done, also `setup-code`, which only root can read |
| `/var/lib/mohur/backups/` | The daily copies of the database, newest seven, for seven days at most |
| `mohurd.service` | Runs as the `mohur` account, sandboxed by systemd |

## Updates

The admin's **Server** page shows which release runs and, when asked, whether
a newer one is out. **Check now** asks GitHub for the latest release list;
**Check once a day** does it daily, and is off until an admin turns it on.
GitHub sees the server's address and nothing else. A newer release is shown
on every page, never installed by itself. When GitHub names a release older
than one this server knows, the page says that too, as someone may be keeping
updates from the server.

To upgrade, on the server:

```sh
sudo mohurd upgrade
```

It fetches the latest release list, checks denyfirst's signature and the
file's hash, replaces the program and restarts every running `mohurd`
service. It goes straight to the latest release: from 1 to 3, not through
2. Data, keys and settings stay as they are.

When GitHub cannot be reached, it asks again, three times in all, and then
ends with nothing changed. When the reason is the server's own name server, it
says so, and `getent hosts github.com` on the server shows what that gives. A
list or a program that does not verify is never asked for again: the command
ends at once. Ctrl+C while it asks ends it too, with nothing changed.

Mohur never goes back to an older release. The data keeps the newest release
that opened it, and an older one refuses to start on it, saying which release
to install instead. So nothing older is kept or put back. Every service is
restarted, whatever becomes of the others, and the command names each that
does not come back, with the `journalctl` line that shows why and the line
that starts it once that is put right. Releases up to v0.2.0 do not check this yet,
and their `mohurd upgrade` still puts the program it replaced back when a
service does not come back.

Upgrade by hand when GitHub goes on naming an older release, to the one the
page knows, and on a server older than v0.3.0, to the latest. Such a server
cannot check the releases after v0.3.0: it says that the release list does not
verify, and not to update. On the server, run the install lines with that
release as `V`, all but the last, and then

```sh
sudo sh install.sh --binary="mohurd_${V}_linux_${A}"
```

Without internet access on the server, run the same lines on another machine,
copy the `~/mohur-V` folder to the server, and there run
`sudo sh install.sh --binary=mohurd_V_linux_amd64` (or `_arm64`) in it, with
`V` the latest release. It refuses a release older than the one
installed, and a program that does not run on the server, such as a copy cut
short, and then changes nothing. It too restarts every running `mohurd`
service, and names each that does not come back. The line of a first install,
with `--server`, changes nothing on a server that has Mohur.

## If the admin cannot sign in

A lost phone alone needs no help: sign in with a recovery code, then set up a
new authenticator on the **Account** page, which also makes new recovery
codes. A forgotten password, or a lost phone together with the recovery codes:
on the server, run

```sh
sudo mohurd reset-admin
```

It prints a one-time code and the server keeps running. On the sign-in page,
choose **Forgot your password?**, enter the code, then set a new password and
scan a new authenticator. The old password, authenticator and recovery codes
stop working, and the admin's other sessions end. The code works once, within
an hour.

## Back up

Once setup is done, the server copies its database every day into
`/var/lib/mohur/backups`, as `mohur-YYYYMMDDTHHMMSSZ.db`, and keeps the newest
seven, for seven days at most: something deleted from the server is in no
copy here after that, even while new copies cannot be made. A copy holds every record of the database at one moment, made while
the server keeps working, and nothing deleted before it. It is sealed with a
key from the instance key, and checked as `mohurd restore` will check it
before it gets its name. A copy is not made when it would leave the disk with
less free room than the database's size and 512 MiB. The admin's **Server**
page shows the newest copy, and why the last one failed if it did. Copies
named after now, made while the server's clock ran ahead, are shown apart;
they go once a copy is made with the clock right.

Those copies are on the server's own disk. To survive the loss of the server:

- Copy the folder `/var/lib/mohur/backups` to another machine every day, with
  the backup tool you use. Only root can read it. A tool that keeps copies
  longer than seven days keeps what was deleted longer too.
- Copy `/etc/mohur/instance.key` once, and keep it apart from the copies: on
  an offline drive, or in a password manager that keeps files. A copy can be
  put back only with this key. Without it, `mohurd` does not start on this
  data either: it makes a key only for a new database, and
  `journalctl -u mohurd` says which key to put back.

Whoever can change the copies on that other machine, but has not the instance
key, cannot change what one holds without `restore` refusing it: no invite or
device can be slipped into a copy for the server to trust once it is back.

What a copy reveals to someone who has it without the instance key: the
organization's name and domain; the names, user names, devices, their public
keys and app versions of its people; who left, on which day, which admin
removed them, and the partners they could write with; who reported whom, when
and for what reason; its partners, with the names, addresses and devices of
their people; and messages and files waiting for delivery, as ciphertext, with
who sent them to whom and when. The
organization's signing key, the admins' authenticator seeds, the Let's
Encrypt account key and certificate, and report notes stay sealed with the
instance key, and passwords are kept only as Argon2id hashes. Message text,
file contents and people's keys are never in a copy: servers only ever hold
ciphertext, and people's keys stay on their computers. Keep the copies as you
would keep the server itself.

Files in transit, in `/var/lib/mohur/blobs`, are not in a copy.

## Restore

On the same server, to go back to a copy:

```sh
sudo systemctl stop mohurd
sudo mohurd restore /var/lib/mohur/backups/mohur-20261203T040000Z.db
sudo systemctl start mohurd
```

`restore` first checks that the file is a whole copy of this organization's
database, opens with the server's instance key, and is sealed with it, as it
was made. It refuses without sudo, while Mohur runs, for any other file, for
a copy changed since the server made it, when `mohur.db`, `blobs` or
`backups` in `/var/lib/mohur` is a link, and for a copy, or a database to
replace, that a newer release than itself opened, and then changes nothing. It says when the copy
was made, from its seal, whatever the file is called. Copies made before
copies were sealed have no seal and are refused; after an upgrade, the server
makes a sealed copy a minute after it starts. It keeps the database it
replaces with the copies, for seven days, and says what it did and what to do
next. It is named `replaced-TIME.db`, apart from the daily copies. When that
database is this organization's, it is kept as a copy made at the restore,
which `restore` takes like any other; otherwise, as when it is damaged, it is
kept as it was.

On a new server, after the old one is lost:

1. Point the server's name at the new server in DNS, and install Mohur there
   as above, with the same `--server` name. Ignore the setup code it prints.
2. Copy the kept instance key and a copy to the new server, then:

   ```sh
   sudo systemctl stop mohurd
   sudo install -m 0640 -o root -g mohur instance.key /etc/mohur/instance.key
   sudo mohurd restore mohur-20261203T040000Z.db
   sudo systemctl start mohurd
   ```

The organization, its key and its admin come back with the copy, and so does
the Let's Encrypt certificate if Mohur got one. The `_mohur` TXT record stays
as it is, and partners keep trusting the server. Without the kept instance
key, `restore` refuses: the copy was made with another key.

What was taken away after the copy was made must not come back with it. On
the same server, `restore` reads the database it replaces, and keeps from it:

- people who left since, who stay gone, and invites withdrawn since;
- devices removed since, also with New device, which stay removed;
- partners disconnected since, which stay disconnected; a partner whose key
  changed since waits until the admin accepts the newer key again; people no
  longer chosen for a partner stay unchosen;
- recovery and reset codes spent since, which stay spent;
- device numbers: they go on from where they were, so a device added since is
  never taken for a new one.

What was added since is not in the copy. People who joined since, and
computers added since, join again with a new invite or code: their app says
the server does not know it and offers **Join again**, which keeps their
conversations on that computer. Partners who connected or asked since are
told the connection ended, and `restore` names them: connect again on the
Partners page.

To undo a restore, put the database it replaced back the same way, with the
name `restore` printed:

```sh
sudo systemctl stop mohurd
sudo mohurd restore /var/lib/mohur/backups/replaced-20261203T101500Z.db
sudo systemctl start mohurd
```

People and computers added between the copy and the first restore are back,
and need no new invite. Whoever left, and whatever was removed, before or
after that restore stays away. Partners connected between the copy and that
restore were told the connection ended: connect again those that `restore`
names. A newer copy put back after an older one works the same way.

If the server is a virtual machine and you rolled it back to a snapshot,
Mohur does not know that. To put a newer copy, kept off the server, back after
that, move the rolled-back database away first, or the people and computers it
does not know count as removed:

```sh
sudo systemctl stop mohurd
sudo mv /var/lib/mohur/mohur.db /var/lib/mohur/rolled-back.db
sudo mohurd restore mohur-20261203T040000Z.db
sudo systemctl start mohurd
```

Then `restore` has nothing to compare, as on a new server, which is told
below. Remove `rolled-back.db` once all is well.
If the admin's password or authenticator changed since, neither the old nor
the new ones work: make a reset code with `sudo mohurd reset-admin` once Mohur
runs, and the admin chooses **Forgot your password?**.

On a new server, or when the database it replaces is damaged, nothing tells
what changed since the copy, and `restore` says so. People, devices and
partners removed since are back: remove them again on the People and Partners
pages. The admin signs in only after a reset, as above, since the password and
authenticator in the copy may be ones replaced since. Device numbers move on
by 32, so a device added since is never taken for a new one. People who
joined since, and computers added since, join again with a new invite or
code, as above. Partners connected since are not in the copy, and `restore`
cannot name them: connect again on the Partners page.

Either way, every invite in the copy stops, since one used since would work
again: the people still to join get a new invite. Reset codes made before the
restore stop working. Codes for adding a device are dropped. Messages that
waited in the copy and were fetched since come again, and the apps drop them
as duplicates. One-time keys in the copy are dropped, as apps may have used
them since; apps upload new ones when they next connect. Files in transit
that the copy does not know are removed, and files it knows that are gone are
forgotten. Requests to connect that waited in the copy are sent to the
partners again, as one may have accepted since.

## Remove Mohur

The copies in `/var/lib/mohur/backups` go with it: copy any you want to keep
first. Then, on the server:

```sh
sudo systemctl disable --now mohurd
sudo rm -rf /var/lib/mohur /etc/mohur /etc/systemd/system/mohurd.service /usr/local/bin/mohurd /usr/local/bin/mohurd.previous
sudo systemctl daemon-reload
sudo userdel mohur
```

Remove the `_mohur` TXT record from your domain, and tell your partners so
they disconnect: their servers keep your organization pinned until they do.
