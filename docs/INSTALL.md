# Install

Mohur runs on a Linux server with systemd, such as Ubuntu 24.04, on x86-64 or
arm64.

## You need

- A name for the server under your domain, such as `mohur.example.com`,
  pointing at the server's public address: an `A` record, and `AAAA` for
  IPv6. Most DNS providers add your domain to the name themselves; there, type
  only the part before it, such as `mohur` where the provider manages
  `example.com`. If the record reads back with your domain twice, type the
  shorter form.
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
    `sudo firewall-cmd --reload`; with nftables, `tcp dport 443 accept` in the
    input chain of `/etc/nftables.conf`, above any rule that drops, then
    `sudo systemctl reload nftables`.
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

## Install

On the server, as a user who may use `sudo`, paste these lines. First set
`V` to the newest release on the
[releases page](https://github.com/denyfirst/mohur/releases), and `SERVER` to
the name above:

<!-- scripts/install-lines-test.sh runs these lines as they are here. -->
```sh
V=vX.Y.Z
SERVER=mohur.example.com
A=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
mkdir -p ~/"mohur-${V}" && cd ~/"mohur-${V}"
for f in "mohurd_${V}_linux_${A}" install.sh SHA256SUMS SHA256SUMS.sig; do for try in 1 2 3; do curl -fsSLO "https://github.com/denyfirst/mohur/releases/download/${V}/${f}" && break; sleep 2; done; done
echo 'releases@denyfirst.dev ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDD7Ie9zRf76RynH052/Abkv5k2nzosQd2DihyQMixVR' > allowed_signers
ssh-keygen -Y verify -f allowed_signers -I releases@denyfirst.dev -n file -s SHA256SUMS.sig < SHA256SUMS && grep -qF "_${V}_" SHA256SUMS && sha256sum --ignore-missing -c SHA256SUMS && test -f install.sh && test -f "mohurd_${V}_linux_${A}" || { rm -f mohurd_* install.sh; echo 'STOP: the download failed or did not verify, and was removed'; }
rm -f allowed_signers SHA256SUMS SHA256SUMS.sig
sudo sh install.sh --binary="mohurd_${V}_linux_${A}" --server="${SERVER}"
```

The check has to print `Good "file" signature for releases@denyfirst.dev with
ED25519 key SHA256:ut6bginhZ4lZINMSXNDv3vJ6fyvmDHhtnoBJH0/Nr9Y`, then
`install.sh: OK` and `mohurd_…: OK`. Otherwise it prints `STOP` and removes
what it downloaded, so the last line has nothing to install. Each line is safe
to paste on its own: one runs whether or not the one before it worked.

Each file is tried up to three times, so a dropped connection is not the end:
a `curl:` error above a good check is a try that was repeated. `STOP` with
`curl:` errors above it means a download kept failing, or `V` names no
release; check `V` and paste the lines again.
`STOP` without them means a file is not what the release's signed list says.

The key is written out rather than fetched: a key fetched from GitHub comes
from the same place as the release, and whoever could replace one could
replace the other. It is the key in [.allowed_signers](../.allowed_signers).
The release is named rather than taken from GitHub's *latest* for the same
reason: a signature says who made a release, not that it is the newest, so a
redirect to an older release would pass it. The `grep` checks that the signed
list is `V`'s.

The last line starts Mohur, says whether the certificate came, and prints a
one-time setup code. Open the server's name in a browser, such as
`https://mohur.example.com/`, enter the code, and follow the page: your
organization, your admin account and an authenticator app. Then the Domain
page shows the one DNS record to add. Until setup is done,
`sudo cat /var/lib/mohur/setup-code` shows the code again. It is never
written to the log, so log lines can be shared when asking for help. Nothing
in the `~/mohur-V` folder is needed afterwards.

Without a certificate yet, the install says why in plain words: for example,
that the name does not point at the server, or that Let's Encrypt could not
connect on port 443. Mohur tries again by itself after 2, 5 and 15 minutes,
after 1 and 3 hours, then every 6 hours, and `journalctl -u mohurd` shows
`certificate ready` once it has one. Let's Encrypt allows five failed checks
of a name an hour; Mohur stays under that, and waits as long as Let's Encrypt
asks when a limit is reached. Once the cause is fixed,
`sudo systemctl restart mohurd` asks again at once. Pasting the install lines
again changes nothing on a server that has Mohur, and says so.

Mohur answers on port 443 itself. A proxy in front of it is not supported yet.

To build `mohurd` yourself instead, `scripts/release-build.ps1` builds the
same bytes from the release's tag (see [RELEASING.md](RELEASING.md)). A public
workflow, Reproduce, rebuilds every release that way and checks it.

Options, added to the last line, at first install only:

| Option | When |
|---|---|
| `--tls-cert=FILE --tls-key=FILE` | A certificate of your own and its key, as PEM files, instead of one from Let's Encrypt. They are copied to `/etc/mohur/tls/`, and Mohur reads them again within a minute after they change there, so whatever renews the certificate must copy the new files there. |
| `--listen=ADDR` | Another address or port than `:443`. Let's Encrypt still connects to port 443, which must reach it. |
| `--resolver=HOST:PORT` | Partners must be looked up through a private DNS server |
| `--extra-ca=FILE` | Partners use certificates from a private authority |
| `--allow-private-partners` | Partner servers are on private addresses, as in a lab |

## What it sets up

| Path | What |
|---|---|
| `/usr/local/bin/mohurd` | The program |
| `/etc/mohur/instance.key` | The key that seals the organization key and the certificate in the database |
| `/etc/mohur/tls/` | Only with `--tls-cert`: your certificate and key |
| `/etc/mohur/mohurd.conf` | The options above |
| `/var/lib/mohur/` | The database and encrypted files in transit; until setup is done, also `setup-code`, which only root can read |
| `mohurd.service` | Runs as the `mohur` account, sandboxed by systemd |

## Updates

The admin's **Server** page shows which release runs and, when asked, whether
a newer one is out. **Check now** asks GitHub for the latest release list;
**Check once a day** does it daily, and is off until an admin turns it on.
GitHub sees the server's address and nothing else. A newer release is shown
on every page, never installed by itself.

To upgrade, on the server:

```sh
sudo mohurd upgrade
```

It fetches the latest release list, checks denyfirst's signature and the
file's hash, keeps the current program as `/usr/local/bin/mohurd.previous`,
replaces it and restarts every running `mohurd` service. If a service does
not come back, the previous program is put back and restarted. Data, keys
and settings stay as they are.

Without internet access on the server, run the install lines on another
machine without the last one, copy the `~/mohur-V` folder to the server, and
there run `sudo sh install.sh --binary=mohurd_V_linux_amd64` (or `_arm64`)
in it.

## If the admin cannot sign in

A forgotten password, or a lost phone together with the recovery codes: on the
server, run

```sh
sudo mohurd reset-admin
```

It prints a one-time code and the server keeps running. On the sign-in page,
choose **Forgot your password?**, enter the code, then set a new password and
scan a new authenticator. The old password, authenticator and recovery codes
stop working, and the admin's other sessions end. The code works once, within
an hour.

## Back up

Copy `/var/lib/mohur` and, separately, `/etc/mohur/instance.key`. The
database is useless without the instance key, and the instance key alone
reveals nothing. The Let's Encrypt certificate is in the database too, so a
restored server does not ask for a new one. Messages are not in the backup in
readable form: servers
only ever hold ciphertext, and people's keys stay on their computers.
