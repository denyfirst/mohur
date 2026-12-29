#!/bin/sh
# Installs or upgrades mohurd on a Linux host with systemd, x86-64 or arm64.
# Run as root. It comes in each release beside mohurd, on the signed list;
# docs/INSTALL.md has the lines that download and check both.
#
# First install:
#   sh install.sh --binary=mohurd_vX.Y.Z_linux_amd64 --server=mohur.example.com
# mohurd then gets its certificate from Let's Encrypt and renews it; the name
# must point at this host, with port 443 open to the internet.
# Upgrade (keeps the data, keys and settings), to the latest release: Mohur
# never goes back to an older one, so an older release is refused.
#   sh install.sh --binary=mohurd_vX.Y.Z_linux_amd64
#
# Optional, first install only:
#   --tls-cert=FILE --tls-key=FILE  your own certificate chain and key (PEM),
#                             instead of one from Let's Encrypt
#   --listen=ADDR             HTTPS address, default :443
#   --resolver=HOST:PORT      DNS server for partner lookups (a private resolver)
#   --extra-ca=FILE           extra certificate authority to trust (a private CA)
#   --allow-private-partners  allow partner servers on private addresses
#
# Every check runs before the first change. The one-time setup code is shown
# at the end of a first install, and only root can read it again, in
# /var/lib/mohur/setup-code, until setup is done. See docs/INSTALL.md.
set -eu
umask 022
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH

refuse() { printf 'install refused: %s\n' "$1" >&2; exit 1; }
say() { printf '==> %s\n' "$1"; }
# older A B: A and B are release names, vX.Y.Z, and A is the older.
older() {
  for v in "$1" "$2"; do
    case "${v}" in v[0-9]*.[0-9]*.[0-9]*) ;; *) return 1 ;; esac
    case "${v#v}" in *[!0-9.]* | *.*.*.* | *..* | *.) return 1 ;; esac
  done
  a="${1#v}." b="${2#v}."
  for part in 1 2 3; do
    x="${a%%.*}" y="${b%%.*}"
    a="${a#*.}" b="${b#*.}"
    test "${x}" -lt "${y}" && return 0
    test "${x}" -gt "${y}" && return 1
  done
  return 1
}

binary='' server='' cert='' key='' listen=':443' resolver='' extra_ca='' private=no
for argument in "$@"; do
  case "${argument}" in
    --binary=*) binary="${argument#*=}" ;;
    --server=*) server="${argument#*=}" ;;
    --tls-cert=*) cert="${argument#*=}" ;;
    --tls-key=*) key="${argument#*=}" ;;
    --listen=*) listen="${argument#*=}" ;;
    --resolver=*) resolver="${argument#*=}" ;;
    --extra-ca=*) extra_ca="${argument#*=}" ;;
    --allow-private-partners) private=yes ;;
    *) refuse "unknown option ${argument} (options take the --name=value form)" ;;
  esac
done

etc=/etc/mohur
conf="${etc}/mohurd.conf"
unit=/etc/systemd/system/mohurd.service
bin=/usr/local/bin/mohurd

# --- Checks -----------------------------------------------------------------
test "$(id -u)" = 0 || refuse 'run as root'
# The release's name for this processor, and the ELF class and machine of a
# program built for it: 64-bit, then x86-64 or AArch64, little-endian.
case "$(uname -sm)" in
  'Linux x86_64') arch=amd64 elf=023e00 ;;
  'Linux aarch64') arch=arm64 elf=02b700 ;;
  *) refuse 'Linux on x86-64 or arm64 only' ;;
esac
test "$(cat /proc/1/comm)" = systemd || refuse 'systemd must be PID 1'
for tool in systemctl journalctl getent useradd install head od sha256sum runuser; do
  command -v "${tool}" >/dev/null 2>&1 || refuse "missing ${tool}"
done
test -n "${binary}" || refuse 'give --binary=PATH'
test -f "${binary}" || refuse "${binary} is not a file"
# Checked without running it: a copied file often has no execute bit, and
# running an unchecked file as root is what this step exists to avoid.
test "$(head -c 4 "${binary}" | od -An -tx1 | tr -d ' \n')" = 7f454c46 || refuse "${binary} is not mohurd (not a Linux program)"
grep -q 'mohur/org/v1' "${binary}" || refuse "${binary} is not mohurd"
test "$(od -An -tx1 -j4 -N1 "${binary}" | tr -d ' \n')$(od -An -tx1 -j18 -N2 "${binary}" | tr -d ' \n')" = "${elf}" \
  || refuse "${binary} is mohurd for another processor; this server takes mohurd_vX.Y.Z_linux_${arch}"

upgrade=no
had_data=no
if test -f /var/lib/mohur/mohur.db; then had_data=yes; fi
# Pasting the install lines again, say to get the certificate after opening a
# firewall, lands here: say what to do instead.
installed() {
  retry=''
  if grep -q -- ' -auto-cert ' "${conf}"; then
    retry=" It asks Let's Encrypt for its certificate again by itself: journalctl -u mohurd shows how that goes, and sudo systemctl restart mohurd asks at once."
  fi
  refuse "Mohur is already installed here, so nothing was changed.${retry} To upgrade it, run sudo mohurd upgrade, or this script with only --binary."
}
if test -f "${conf}" && test -f "${unit}"; then
  upgrade=yes
  for option in "${server}" "${cert}" "${key}" "${resolver}" "${extra_ca}"; do
    test -z "${option}" || installed
  done
  test "${private}" = no || installed
else
  test ! -e "${unit}" || refuse "${unit} exists without ${conf}; remove it first"
  if test "${had_data}" = yes && test ! -f "${etc}/instance.key"; then
    refuse "/var/lib/mohur holds data but ${etc}/instance.key is missing; restore it from the backup first"
  fi
  case "${server}" in
    '' | *[!a-z0-9.:-]* | .* | *..* | *. ) refuse 'give --server=NAME, the name people and partners use, such as mohur.example.com' ;;
  esac
  if test -n "${cert}${key}"; then
    test -n "${cert}" && test -n "${key}" || refuse 'give both --tls-cert and --tls-key, or neither for a certificate from Let'\''s Encrypt'
    test -f "${cert}" || refuse "${cert} is not a file"
    test -f "${key}" || refuse "${key} is not a file"
    grep -q 'BEGIN CERTIFICATE' "${cert}" || refuse "${cert} holds no PEM certificate"
    grep -q 'PRIVATE KEY' "${key}" || refuse "${key} holds no PEM private key"
  else
    case "${server}" in
      *:*) refuse 'give --server without a port: Let'\''s Encrypt checks the name on port 443' ;;
      *.*) ;;
      *) refuse 'give --server=NAME, the name people and partners use, such as mohur.example.com' ;;
    esac
  fi
  case "${listen}" in *:[0-9]*) ;; *) refuse '--listen takes HOST:PORT or :PORT' ;; esac
  case "${resolver}" in '' | *:[0-9]*) ;; *) refuse '--resolver takes HOST:PORT' ;; esac
  if test -n "${extra_ca}"; then
    grep -q 'BEGIN CERTIFICATE' "${extra_ca}" || refuse "${extra_ca} holds no PEM certificate"
  fi
fi

# --- Upgrade ----------------------------------------------------------------
if test "${upgrade}" = yes; then
  say 'Upgrading mohurd; data, keys and settings stay as they are'
  install -m 0755 -o root -g root "${binary}" "${bin}.new"
  # Each program says which release it is, as nobody, who can change
  # nothing here. A development build is no release, older or newer.
  installed="$(runuser -u nobody -- "${bin}" version 2>/dev/null || true)"
  given="$(runuser -u nobody -- "${bin}.new" version 2>/dev/null || true)"
  # Nothing is put back afterwards, so a program that does not run here must
  # not take the place of one that does: a copy cut short, for one.
  if test -z "${given}"; then
    rm -f "${bin}.new"
    refuse "${binary} does not run on this server, so nothing was changed. Copy it here again and check it against the signed list, as docs/INSTALL.md says"
  fi
  if older "${given}" "${installed}"; then
    rm -f "${bin}.new"
    refuse "${binary} is ${given}, older than the installed ${installed}, so nothing was changed. Mohur does not go back to an older release: install the latest"
  fi
  mv -f "${bin}.new" "${bin}"
  # Upgrades before this one kept the program they replaced.
  rm -f "${bin}.previous"
  # Every service that runs this program, as mohurd upgrade does: one more
  # organization on the same server has its own, such as mohurd-gamma.
  units="mohurd.service $(systemctl list-units --type=service --state=active --plain --no-legend --no-pager 'mohurd-*.service' | cut -d' ' -f1)"
  for unit in ${units}; do
    say "Restarting ${unit}"
    systemctl restart "${unit}" || true
  done
  sleep 2
  down=''
  for unit in ${units}; do
    systemctl is-active --quiet "${unit}" && continue
    down="${down} ${unit}"
    journalctl -u "${unit}" -n 30 --no-pager >&2
    printf '%s\n' "${given} is installed, and ${unit} did not start with it; its log is above. Mohur does not go back to an older release: put that right, and start it with systemctl start ${unit}" >&2
  done
  test -z "${down}" || exit 1
  say "Upgraded to ${given}"
  exit 0
fi

# --- First install ----------------------------------------------------------
say 'Creating the mohur service account'
getent group mohur >/dev/null || groupadd --system mohur
getent passwd mohur >/dev/null || useradd --system --gid mohur --no-create-home --home-dir /var/lib/mohur --shell /usr/sbin/nologin mohur

say 'Installing files'
install -m 0755 -o root -g root "${binary}" "${bin}"
install -d -m 0750 -o root -g mohur "${etc}"
if test -n "${cert}"; then
  install -d -m 0750 -o root -g mohur "${etc}/tls"
  install -m 0640 -o root -g mohur "${cert}" "${etc}/tls/fullchain.pem"
  install -m 0640 -o root -g mohur "${key}" "${etc}/tls/privkey.pem"
fi
if test ! -f "${etc}/instance.key"; then
  # The instance key seals the organization key, authenticator seeds and the
  # Let's Encrypt certificate in the database. Keep a copy with every backup
  # of /var/lib/mohur, apart from it.
  head -c 32 /dev/urandom > "${etc}/instance.key.new"
  chown root:mohur "${etc}/instance.key.new"
  chmod 0640 "${etc}/instance.key.new"
  mv "${etc}/instance.key.new" "${etc}/instance.key"
fi
if test -n "${cert}"; then
  options="-listen ${listen} -cert ${etc}/tls/fullchain.pem -cert-key ${etc}/tls/privkey.pem"
else
  options="-listen ${listen} -auto-cert ${server}"
fi
test -z "${resolver}" || options="${options} -resolver ${resolver}"
if test -n "${extra_ca}"; then
  install -m 0644 -o root -g root "${extra_ca}" "${etc}/extra-ca.pem"
  options="${options} -extra-ca ${etc}/extra-ca.pem"
fi
test "${private}" = no || options="${options} -allow-private-partners"
{
  printf '# Written by install.sh. Server: %s\n' "${server}"
  printf 'MOHURD_OPTIONS=%s\n' "${options}"
} > "${conf}.new"
chmod 0644 "${conf}.new"
mv "${conf}.new" "${conf}"

cat > "${unit}.new" <<'UNIT'
[Unit]
Description=Mohur server
Documentation=https://github.com/denyfirst/mohur
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=mohur
Group=mohur
EnvironmentFile=/etc/mohur/mohurd.conf
ExecStart=/usr/local/bin/mohurd -data /var/lib/mohur -instance-key /etc/mohur/instance.key $MOHURD_OPTIONS
Restart=on-failure
RestartSec=5
StateDirectory=mohur
StateDirectoryMode=0700
UMask=0077
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
ProtectProc=invisible
ProcSubset=pid
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged
SystemCallErrorNumber=EPERM
LimitNOFILE=8192
TasksMax=512
MemoryMax=1G

[Install]
WantedBy=multi-user.target
UNIT
chmod 0644 "${unit}.new"
mv "${unit}.new" "${unit}"

say 'Starting mohurd'
if test -z "${cert}"; then
  say "It asks Let's Encrypt for a certificate for ${server}, which accepts the Let's Encrypt Subscriber Agreement: https://letsencrypt.org/repository/"
fi
since="$(date +%s)"
systemctl daemon-reload
systemctl enable --now mohurd.service >/dev/null 2>&1
log() { journalctl -u mohurd.service --since "@${since}" --no-pager -o cat 2>/dev/null || true; }
# Without an admin, mohurd writes a new setup code to a file only root can read,
# then says so in the log; the code itself never goes to the log.
setup_file=/var/lib/mohur/setup-code
code=''
for _ in 1 2 3 4 5 6 7 8 9 10; do
  sleep 1
  if log | grep -q '^Mohur is not set up yet\.'; then
    code="$(grep -E '^[A-Z2-7]{4}(-[A-Z2-7]{1,4})+$' "${setup_file}" 2>/dev/null | head -n 1)" || true
  fi
  test -z "${code}" || break
done
systemctl is-active --quiet mohurd.service || { journalctl -u mohurd.service -n 30 --no-pager >&2; refuse 'mohurd did not start; the log is above'; }

# With a certificate from Let's Encrypt, say whether it came, and if not, why.
note=''
if test -z "${cert}"; then
  line='' waited=0
  while test "${waited}" -lt 120; do
    line="$(log | grep -E 'msg="(certificate ready|no certificate yet)"' | tail -n 1)" || true
    test -z "${line}" || break
    sleep 1
    waited=$((waited + 1))
  done
  case "${line}" in
    *'msg="certificate ready"'*)
      note="It has a certificate from Let's Encrypt until $(printf '%s\n' "${line}" | sed -n 's/.* until=\([0-9-]*\).*/\1/p'), and renews it by itself." ;;
    *'msg="no certificate yet"'*)
      # The log quotes the reason and escapes the quotes in it.
      note="It has no certificate yet. $(printf '%s\n' "${line}" | sed -n -E 's/.* problem="(([^"\\]|\\.)*)".*/\1/p' | sed 's/\\"/"/g')
It tries again by itself; journalctl -u mohurd shows when it has one.
Once the cause is fixed, sudo systemctl restart mohurd asks again at once." ;;
    *)
      note="It is still getting its certificate; journalctl -u mohurd shows when it has one." ;;
  esac
fi

if test -z "${code}"; then
  if test "${had_data}" = yes; then
    say "Mohur is installed over its existing data. Open https://${server}/ and sign in as before."
    test -z "${note}" || printf '%s\n' "${note}"
    exit 0
  fi
  refuse "mohurd started but wrote no setup code to ${setup_file}; see journalctl -u mohurd"
fi

cat <<DONE

Mohur is installed.${note:+ ${note}}

  1. Open https://${server}/ in a browser.
  2. Enter this setup code. It works once, for 24 hours:

       ${code}

     Until setup is done, sudo cat ${setup_file} shows it again.
  3. Then add the DNS record the Domain page shows.

DONE
