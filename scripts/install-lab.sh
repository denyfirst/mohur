#!/bin/sh
# Installs mohurd with scripts/install.sh on this Linux host, as an operator
# would, then checks it: refusals, file modes, a setup code kept out of the
# log, HTTPS, the systemd sandbox, a whole setup through the API, an upgrade
# that keeps everything, the daily copy, a restore on the same host and on a
# new one with the instance key kept apart, and a new host installed with the
# lines in docs/INSTALL.md, whose certificate comes from Let's Encrypt, and
# the lines pasted again. CI runs it on fresh x86-64 and arm64 runners; do
# not run it on a host that matters (it uses sudo).
set -eu
root="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
fail() { printf 'install lab failed: %s\n' "$1" >&2; exit 1; }
expect_refusal() {
  # expect_refusal "words the refusal must contain" install.sh arguments...
  words="$1"; shift
  if sudo sh "${root}/scripts/install.sh" "$@" > "${work}/out" 2>&1; then fail "accepted: $*"; fi
  grep -q "install refused: .*${words}" "${work}/out" || { cat "${work}/out" >&2; fail "refused for another reason: $*"; }
}
wait_https() {
  i=0
  until test "$(curl_lab -o /dev/null -w '%{http_code}' "${url}/.well-known/mohur" 2>/dev/null)" = 200; do
    i=$((i + 1)); test "${i}" -le 30 || fail 'mohurd did not serve its organization after a start'
    sleep 1
  done
}

cd "${root}"
go build -trimpath -o "${work}/mohurd" ./cmd/mohurd
# The same program for the other processor, which this host must refuse.
case "$(uname -m)" in
  x86_64) arch=amd64 other=arm64 ;;
  aarch64) arch=arm64 other=amd64 ;;
  *) fail "no release is built for $(uname -m)" ;;
esac
GOARCH="${other}" go build -trimpath -o "${work}/mohurd-${other}" ./cmd/mohurd
# Operators copy the binary with scp, which drops the execute bit; install that way.
chmod 0644 "${work}/mohurd" "${work}/mohurd-${other}"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 -subj /CN=mohur.ci.test \
  -addext subjectAltName=DNS:mohur.ci.test -keyout "${work}/key.pem" -out "${work}/cert.pem" 2>/dev/null
printf '#!/bin/sh\necho not mohurd\n' > "${work}/fake"
chmod 755 "${work}/fake"

echo '--- refusals before any change'
expect_refusal 'give --binary' --server=mohur.ci.test
expect_refusal 'is not mohurd' --binary="${work}/fake" --server=mohur.ci.test --tls-cert="${work}/cert.pem" --tls-key="${work}/key.pem"
expect_refusal 'is not mohurd' --binary=/bin/true --server=mohur.ci.test --tls-cert="${work}/cert.pem" --tls-key="${work}/key.pem"
expect_refusal "mohurd for another processor; this server takes mohurd_vX.Y.Z_linux_${arch}" --binary="${work}/mohurd-${other}" \
  --server=mohur.ci.test --tls-cert="${work}/cert.pem" --tls-key="${work}/key.pem"
expect_refusal 'give --server' --binary="${work}/mohurd" --tls-cert="${work}/cert.pem" --tls-key="${work}/key.pem"
expect_refusal 'give both --tls-cert and --tls-key' --binary="${work}/mohurd" --server=mohur.ci.test --tls-cert="${work}/cert.pem"
expect_refusal 'give both --tls-cert and --tls-key' --binary="${work}/mohurd" --server=mohur.ci.test --tls-key="${work}/key.pem"
expect_refusal 'without a port' --binary="${work}/mohurd" --server=mohur.ci.test:8443
expect_refusal 'give --server=NAME' --binary="${work}/mohurd" --server=mohur
expect_refusal 'give --server=NAME' --binary="${work}/mohurd" --server=mohur.ci.test.
expect_refusal 'holds no PEM private key' --binary="${work}/mohurd" --server=mohur.ci.test --tls-cert="${work}/cert.pem" --tls-key="${work}/cert.pem"
expect_refusal 'unknown option' --binary="${work}/mohurd" --server mohur.ci.test
test ! -e /etc/mohur || fail 'a refused install left /etc/mohur behind'
getent passwd mohur >/dev/null && fail 'a refused install created the account'

echo '--- install'
sudo sh scripts/install.sh --binary="${work}/mohurd" --server=mohur.ci.test --tls-cert="${work}/cert.pem" \
  --tls-key="${work}/key.pem" --listen=127.0.0.1:8443 | tee "${work}/install.out"
code="$(sed -n 's/^ \{7\}\([A-Z2-7-]\{20,\}\)$/\1/p' "${work}/install.out")"
test -n "${code}" || fail 'no setup code shown'

echo '--- files'
check_mode() { test "$(sudo stat -c '%a %U %G' "$1")" = "$2" || fail "$1 is $(sudo stat -c '%a %U %G' "$1"), want $2"; }
check_mode /etc/mohur '750 root mohur'
check_mode /etc/mohur/instance.key '640 root mohur'
check_mode /etc/mohur/tls/privkey.pem '640 root mohur'
check_mode /var/lib/mohur '700 mohur mohur'
check_mode /var/lib/mohur/mohur.db '600 mohur mohur'
check_mode /usr/local/bin/mohurd '755 root root'
check_mode /var/lib/mohur/setup-code '600 mohur mohur'
test "$(sudo stat -c %s /etc/mohur/instance.key)" = 32 || fail 'instance key is not 32 bytes'
test "$(sudo cat /var/lib/mohur/setup-code)" = "${code}" || fail 'the setup code file does not hold the code shown'

echo '--- the setup code is not in the log'
sudo journalctl -u mohurd.service --no-pager -o cat > "${work}/journal"
grep -qF 'sudo cat /var/lib/mohur/setup-code' "${work}/journal" || { cat "${work}/journal" >&2; fail 'the log does not say where the setup code is'; }
if grep -qF -e "${code}" -e "$(printf '%s' "${code}" | tr -d -)" "${work}/journal"; then fail 'the setup code is in the log'; fi

echo '--- HTTPS and the sandbox'
url=https://mohur.ci.test:8443
curl_lab() { curl --silent --show-error --cacert "${work}/cert.pem" --resolve mohur.ci.test:8443:127.0.0.1 "$@"; }
test "$(curl_lab -o /dev/null -w '%{http_code}' "${url}/setup")" = 200 || fail 'the setup page did not load'
test "$(curl_lab -o /dev/null -w '%{http_code}' "${url}/.well-known/mohur")" = 404 || fail 'an organization document before setup'
curl_lab -sI "${url}/" | grep -qi '^content-security-policy:' || fail 'no content security policy'
systemctl show mohurd -p User -p NoNewPrivileges -p ProtectSystem -p MemoryDenyWriteExecute | tee "${work}/props"
grep -qx 'User=mohur' "${work}/props" && grep -qx 'NoNewPrivileges=yes' "${work}/props" && grep -qx 'ProtectSystem=strict' "${work}/props" \
  || fail 'the unit is not sandboxed as written'
systemd-analyze security mohurd.service --no-pager | tail -n 1

echo '--- an admin reset code: only with sudo, while the service runs'
if /usr/local/bin/mohurd reset-admin > "${work}/reset.out" 2>&1; then fail 'reset-admin worked without sudo'; fi
grep -q 'run this with sudo' "${work}/reset.out" || { cat "${work}/reset.out" >&2; fail 'reset-admin without sudo did not say why'; }
reset="$(sudo /usr/local/bin/mohurd reset-admin | sed -n 's/^ \{4\}\([A-Z2-7-]\{20,\}\)$/\1/p')"
test -n "${reset}" || fail 'reset-admin showed no code'
systemctl is-active --quiet mohurd || fail 'reset-admin stopped the service'

echo '--- setup, invite, join, sign-in and reset through the sandboxed service'
grep -q mohur.ci.test /etc/hosts || echo '127.0.0.1 mohur.ci.test' | sudo tee -a /etc/hosts >/dev/null
MOHUR_LAB_URL="${url}" MOHUR_LAB_CA="${work}/cert.pem" MOHUR_LAB_CODE="${code}" MOHUR_LAB_RESET="${reset}" MOHUR_LAB_SEED="${work}/seed" \
  go test -tags=installlab -run '^TestInstalledServer$' -count=1 -v ./internal/server/ > "${work}/flow.out" 2>&1 \
  || { cat "${work}/flow.out" >&2; fail 'the setup flow failed'; }
grep -q -- '--- PASS: TestInstalledServer' "${work}/flow.out" || { cat "${work}/flow.out" >&2; fail 'the setup flow did not run'; }
sudo test ! -e /var/lib/mohur/setup-code || fail 'the setup code file stayed after setup'

echo '--- the licences come with the program'
/usr/local/bin/mohurd licences > "${work}/licences"
grep -q 'GNU Affero General Public License' "${work}/licences" && grep -q '^Copyright 2009 The Go Authors' "${work}/licences" \
  || fail 'mohurd licences does not show them'

echo '--- upgrade keeps keys and data'
before_key="$(sudo sha256sum /etc/mohur/instance.key)"
# The install lines pasted again: nothing changes, and it says what to do instead.
expect_refusal 'Mohur is already installed here, so nothing was changed' --binary="${work}/mohurd" --server=mohur.ci.test
grep -q 'run sudo mohurd upgrade' "${work}/out" || { cat "${work}/out" >&2; fail 'the refusal does not say how to upgrade'; }
if grep -q 'Encrypt' "${work}/out"; then cat "${work}/out" >&2; fail 'a server with its own certificate was told about Let'\''s Encrypt'; fi
echo '--- never an older release'
# Two release-named builds of this tree. The older is refused by install.sh,
# and, put in place by hand, by the data the newer one opened.
for v in v0.0.1 v0.0.2; do
  go build -trimpath -ldflags "-X main.version=${v}" -o "${work}/mohurd-${v}" ./cmd/mohurd
done
chmod 0644 "${work}/mohurd-v0.0.1" "${work}/mohurd-v0.0.2"
sudo touch /usr/local/bin/mohurd.previous
# A second organization on this server: another service with the same program.
sudo install -d -m 0700 -o mohur -g mohur /var/lib/mohur-gamma
sudo cp /etc/mohur/instance.key /etc/mohur/gamma.key
sudo chown root:mohur /etc/mohur/gamma.key
sudo sed -e 's#-data /var/lib/mohur -instance-key /etc/mohur/instance.key#-data /var/lib/mohur-gamma -instance-key /etc/mohur/gamma.key#' \
  -e 's#$MOHURD_OPTIONS#-listen 127.0.0.1:8444 -cert /etc/mohur/tls/fullchain.pem -cert-key /etc/mohur/tls/privkey.pem#' \
  -e 's#^StateDirectory=mohur$#StateDirectory=mohur-gamma#' /etc/systemd/system/mohurd.service | sudo tee /etc/systemd/system/mohurd-gamma.service >/dev/null
sudo systemctl daemon-reload
sudo systemctl start mohurd-gamma.service
runs() { sudo sha256sum "/proc/$(systemctl show -p MainPID --value "$1")/exe" | cut -d' ' -f1; }
sudo sh scripts/install.sh --binary="${work}/mohurd-v0.0.2" > "${work}/out" 2>&1 || { cat "${work}/out" >&2; fail 'the upgrade to a release failed'; }
grep -q '^==> Upgraded to v0.0.2$' "${work}/out" || { cat "${work}/out" >&2; fail 'the upgrade did not say to which release'; }
for unit in mohurd.service mohurd-gamma.service; do
  test "$(runs "${unit}")" = "$(sha256sum "${work}/mohurd-v0.0.2" | cut -d' ' -f1)" || fail "${unit} does not run the new release"
done
test "$(/usr/local/bin/mohurd version)" = v0.0.2 || fail 'the release is not installed'
sudo test ! -e /usr/local/bin/mohurd.previous || fail 'the program an earlier upgrade kept is still there'
wait_https
installed="$(sudo sha256sum /usr/local/bin/mohurd)"
expect_refusal "mohurd-v0.0.1 is v0.0.1, older than the installed v0.0.2, so nothing was changed. Mohur does not go back to an older release" --binary="${work}/mohurd-v0.0.1"
test "$(sudo sha256sum /usr/local/bin/mohurd)" = "${installed}" || fail 'a refused older release replaced the program'
sudo test ! -e /usr/local/bin/mohurd.new || fail 'the refused release was left beside the program'
sudo systemctl is-active --quiet mohurd.service || fail 'mohurd stopped for a refused older release'
echo '--- a program that does not run here, and a service that does not come back'
# Cut short after the last place that has Mohur's name, so that it still looks
# like the program.
last="$(grep -abo 'mohur/org/v1' "${work}/mohurd-v0.0.2" | tail -n 1 | cut -d: -f1)"
head -c "$((last + 20))" "${work}/mohurd-v0.0.2" > "${work}/mohurd-short"
expect_refusal 'mohurd-short does not run on this server, so nothing was changed' --binary="${work}/mohurd-short"
test "$(sudo sha256sum /usr/local/bin/mohurd)" = "${installed}" || fail 'a program that does not run replaced the one that does'
sudo test ! -e /usr/local/bin/mohurd.new || fail 'the program that does not run was left beside the one that does'
sudo systemctl is-active --quiet mohurd.service || fail 'mohurd stopped for a refused program'
# Both down: each is named, not only the first.
sudo mv /etc/mohur/instance.key /etc/mohur/instance.away
sudo mv /etc/mohur/gamma.key /etc/mohur/gamma.away
if sudo sh scripts/install.sh --binary="${work}/mohurd-v0.0.2" > "${work}/out" 2>&1; then cat "${work}/out" >&2; fail 'two services that did not come back were called upgraded'; fi
for unit in mohurd.service mohurd-gamma.service; do
  grep -q "^v0.0.2 is installed, and ${unit} did not start with it; its log is above.* start it with systemctl start ${unit}$" "${work}/out" \
    || { cat "${work}/out" >&2; fail "the upgrade did not say that ${unit} is down"; }
done
sudo mv /etc/mohur/instance.away /etc/mohur/instance.key
sudo mv /etc/mohur/gamma.away /etc/mohur/gamma.key
sudo systemctl reset-failed mohurd.service mohurd-gamma.service 2>/dev/null || true
sudo systemctl restart mohurd.service mohurd-gamma.service
wait_https
sudo mv /etc/mohur/gamma.key /etc/mohur/gamma.away
if sudo sh scripts/install.sh --binary="${work}/mohurd-v0.0.2" > "${work}/out" 2>&1; then cat "${work}/out" >&2; fail 'a service that did not come back was called upgraded'; fi
grep -q '^v0.0.2 is installed, and mohurd-gamma.service did not start with it; its log is above. Mohur does not go back to an older release: put that right, and start it with systemctl start mohurd-gamma.service$' "${work}/out" \
  || { cat "${work}/out" >&2; fail 'the upgrade did not say which service is down and what to do'; }
sudo systemctl is-active --quiet mohurd.service || fail 'mohurd is down for a fault of the other service'
sudo systemctl stop mohurd-gamma.service
sudo systemctl reset-failed mohurd-gamma.service 2>/dev/null || true
sudo rm -rf /etc/systemd/system/mohurd-gamma.service /etc/mohur/gamma.away /var/lib/mohur-gamma
sudo systemctl daemon-reload
wait_https
sudo systemctl stop mohurd.service
sudo install -m 0755 "${work}/mohurd-v0.0.1" /usr/local/bin/mohurd
since="$(date '+%Y-%m-%d %H:%M:%S')"
sudo systemctl start mohurd.service || true
sleep 2
if sudo systemctl is-active --quiet mohurd.service; then fail 'an older release started on data a newer one opened'; fi
sudo journalctl -u mohurd.service --since "${since}" --no-pager -o cat > "${work}/older.log"
grep -q "this server's data was last opened by Mohur v0.0.2, and this is v0.0.1, an older release, so nothing was changed" "${work}/older.log" \
  || { cat "${work}/older.log" >&2; fail 'the older release did not say why it stopped'; }
sudo systemctl stop mohurd.service
sudo systemctl reset-failed mohurd.service
sudo install -m 0755 "${work}/mohurd-v0.0.2" /usr/local/bin/mohurd
sudo systemctl start mohurd.service
wait_https

echo '--- an instance key that does not fit'
# mohurd makes a key only with a new database. With the key gone, or another
# in its place, it does not start, changes nothing, and says which to put back.
sudo systemctl stop mohurd.service
db_before="$(sudo sha256sum /var/lib/mohur/mohur.db)"
sudo cp -p /etc/mohur/instance.key "${work}/instance.key.kept"
sudo rm /etc/mohur/instance.key
for case in missing other; do
  if test "${case}" = other; then
    sudo sh -c 'head -c 32 /dev/urandom > /etc/mohur/instance.key'
    sudo chown root:mohur /etc/mohur/instance.key
    sudo chmod 0640 /etc/mohur/instance.key
    want="the instance key /etc/mohur/instance.key does not open this server's data in /var/lib/mohur, so nothing was changed. Put back the key the data was made with"
  else
    want="the instance key /etc/mohur/instance.key is missing, and /var/lib/mohur holds this server's data, so nothing was changed. Only the key the data was made with opens it: put that key back at /etc/mohur/instance.key"
  fi
  since="$(date '+%Y-%m-%d %H:%M:%S')"
  sudo systemctl start mohurd.service || true
  sleep 2
  if sudo systemctl is-active --quiet mohurd.service; then fail "mohurd started with the instance key ${case}"; fi
  sudo journalctl -u mohurd.service --since "${since}" --no-pager -o cat > "${work}/key.log"
  grep -qF "${want}" "${work}/key.log" || { cat "${work}/key.log" >&2; fail "mohurd did not say why the instance key ${case} does not fit"; }
  sudo systemctl stop mohurd.service
  sudo systemctl reset-failed mohurd.service
  if test "${case}" = missing; then
    sudo test ! -e /etc/mohur/instance.key || fail 'mohurd made an instance key for data made with another'
  fi
done
test "$(sudo sha256sum /var/lib/mohur/mohur.db)" = "${db_before}" || fail 'a refused instance key changed the database'
sudo install -m 0640 -o root -g mohur "${work}/instance.key.kept" /etc/mohur/instance.key
sudo rm -f "${work}/instance.key.kept"
sudo systemctl start mohurd.service
wait_https

# Copies made before now may predate the admin reset; the restores below
# want one made after this restart.
sudo rm -rf /var/lib/mohur/backups
sudo sh scripts/install.sh --binary="${work}/mohurd"
test "$(sudo sha256sum /etc/mohur/instance.key)" = "${before_key}" || fail 'the upgrade changed the instance key'
test "$(curl_lab -o /dev/null -w '%{http_code}' "${url}/.well-known/mohur")" = 200 || fail 'the organization is gone after the upgrade'
sudo test ! -e /var/lib/mohur/setup-code || fail 'a setup code file after a restart with an admin'

echo '--- daily copies of the database'
# The first copy comes a minute after a start with an admin, here the
# upgrade's restart.
i=0
until sudo sh -c 'ls /var/lib/mohur/backups/mohur-*.db' >/dev/null 2>&1; do
  i=$((i + 1)); test "${i}" -le 150 || fail 'no copy within 150 seconds of a start'
  sleep 1
done
copy="$(sudo sh -c 'ls /var/lib/mohur/backups/mohur-*.db' | tail -n 1)"
check_mode /var/lib/mohur/backups '700 mohur mohur'
check_mode "${copy}" '600 mohur mohur'
sudo journalctl -u mohurd.service --no-pager -o cat | grep -q 'backup copy made' || fail 'the log does not say a copy was made'
if sudo ls -A /var/lib/mohur/backups | grep -q '^\.mohur-partial-'; then fail 'a copy cut short is left'; fi

echo '--- restore: only with sudo, only while mohurd is stopped, only a copy'
doc="$(curl_lab "${url}/.well-known/mohur")"
if /usr/local/bin/mohurd restore "${copy}" > "${work}/restore.out" 2>&1; then fail 'restore worked without sudo'; fi
grep -q 'run it with sudo' "${work}/restore.out" || { cat "${work}/restore.out" >&2; fail 'restore without sudo did not say why'; }
if sudo /usr/local/bin/mohurd restore "${copy}" > "${work}/restore.out" 2>&1; then fail 'restore worked while mohurd runs'; fi
grep -q 'Stop it first: sudo systemctl stop mohurd' "${work}/restore.out" || { cat "${work}/restore.out" >&2; fail 'restore while running did not say what to do'; }
sudo systemctl stop mohurd
db="$(sudo sha256sum /var/lib/mohur/mohur.db)"
printf 'not a database\n' > "${work}/notes.db"
if sudo /usr/local/bin/mohurd restore "${work}/notes.db" > "${work}/restore.out" 2>&1; then fail 'restore took a file that is no copy'; fi
grep -q 'so nothing was changed' "${work}/restore.out" || { cat "${work}/restore.out" >&2; fail 'a refused restore did not say nothing changed'; }
test "$(sudo sha256sum /var/lib/mohur/mohur.db)" = "${db}" || fail 'a refused restore changed the database'
# The database itself is whole, but only a copy the server made is sealed.
sudo install -m 0600 /var/lib/mohur/mohur.db "${work}/live.db"
if sudo /usr/local/bin/mohurd restore "${work}/live.db" > "${work}/restore.out" 2>&1; then fail 'restore took the database itself, which has no seal'; fi
grep -q 'it has no seal, so it is not a copy a Mohur server made' "${work}/restore.out" || { cat "${work}/restore.out" >&2; fail 'restore did not say the file has no seal'; }
test "$(sudo sha256sum /var/lib/mohur/mohur.db)" = "${db}" || fail 'a refused restore changed the database'

echo '--- restore on the same server'
sudo /usr/local/bin/mohurd restore "${copy}" | tee "${work}/restore.out"
grep -q 'The copy of CI LLC (ci.test), made [0-9]\{1,2\} [A-Z][a-z]* 20[0-9][0-9] at [0-9][0-9]:[0-9][0-9] UTC, is back in place' "${work}/restore.out" || fail 'restore did not say what it put back and when it was made'
grep -q 'The database it replaced was read, so what was taken away since the copy stays away' "${work}/restore.out" || fail 'the restore on the same server did not read the database it replaced'
if grep -q 'sudo mohurd reset-admin' "${work}/restore.out"; then fail 'an admin whose credentials did not change was asked for a reset'; fi
check_mode /var/lib/mohur/mohur.db '600 mohur mohur'
kept="$(sed -n 's/^The database it replaced is kept as a copy, \(\/var\/lib\/mohur\/backups\/replaced-[0-9]\{8\}T[0-9]\{6\}Z\(-[0-9]\{1,2\}\)\{0,1\}\.db\), which restore takes like any other, until seven days from now\.$/\1/p' "${work}/restore.out")"
test -n "${kept}" || fail 'the replaced database is not kept as a copy'
check_mode "${kept}" '600 mohur mohur'
if sudo sh -c 'ls /var/lib/mohur/mohur.db.?*' >/dev/null 2>&1; then fail 'the replaced database is kept beside the database'; fi
sudo systemctl start mohurd
wait_https
test "$(curl_lab "${url}/.well-known/mohur")" = "${doc}" || fail 'the organization changed with the restore'

echo '--- restore on a new server, with the instance key kept apart from the copy'
sudo install -m 0600 "${copy}" "${work}/kept.db"
sudo install -m 0600 /etc/mohur/instance.key "${work}/kept.key"
sudo systemctl disable --now mohurd.service >/dev/null 2>&1
sudo rm -rf /etc/mohur /var/lib/mohur /etc/systemd/system/mohurd.service
sudo systemctl daemon-reload
sudo sh scripts/install.sh --binary="${work}/mohurd" --server=mohur.ci.test --tls-cert="${work}/cert.pem" \
  --tls-key="${work}/key.pem" --listen=127.0.0.1:8443 > "${work}/install2.out"
sudo systemctl stop mohurd
if sudo /usr/local/bin/mohurd restore "${work}/kept.db" > "${work}/restore.out" 2>&1; then fail 'a copy was put back under another instance key'; fi
grep -q 'made with another instance key, so nothing was changed' "${work}/restore.out" || { cat "${work}/restore.out" >&2; fail 'the other key was not named'; }
sudo install -m 0640 -o root -g mohur "${work}/kept.key" /etc/mohur/instance.key
sudo /usr/local/bin/mohurd restore "${work}/kept.db" | tee "${work}/restore.out"
grep -q 'could not be read (it holds no organization yet)' "${work}/restore.out" || fail 'the restore on a new server did not say it had nothing to compare'
grep -q 'sudo mohurd reset-admin' "${work}/restore.out" || fail 'the restore on a new server did not ask for an admin reset'
kept="$(sed -n 's/^The database it replaced could not be read as this organization.s, so it is kept as it was, as \(\/var\/lib\/mohur\/backups\/replaced-[0-9]\{8\}T[0-9]\{6\}Z\(-[0-9]\{1,2\}\)\{0,1\}\.db\), until seven days from now\.$/\1/p' "${work}/restore.out")"
test -n "${kept}" || fail 'the new install'\''s database is not kept as it was'
check_mode /var/lib/mohur/backups '700 mohur mohur'
check_mode "${kept}" '600 mohur mohur'
sudo systemctl start mohurd
wait_https
reset="$(sudo /usr/local/bin/mohurd reset-admin | sed -n 's/^ \{4\}\([A-Z2-7-]\{20,\}\)$/\1/p')"
test -n "${reset}" || fail 'reset-admin showed no code after the restore'
test "$(curl_lab "${url}/.well-known/mohur")" = "${doc}" || fail 'the organization changed on the new server'
sudo test ! -e /var/lib/mohur/setup-code || fail 'the new install'\''s setup code outlived the restore'
MOHUR_LAB_URL="${url}" MOHUR_LAB_CA="${work}/cert.pem" MOHUR_LAB_SEED="${work}/seed" MOHUR_LAB_RESET="${reset}" \
  go test -tags=installlab -run '^TestRestoredServer$' -count=1 -v ./internal/server/ > "${work}/restored.out" 2>&1 \
  || { cat "${work}/restored.out" >&2; fail 'the admin cannot sign in after the restore'; }
grep -q -- '--- PASS: TestRestoredServer' "${work}/restored.out" || { cat "${work}/restored.out" >&2; fail 'the restored sign-in did not run'; }

echo '--- a new host, installed with the lines in INSTALL.md, with a certificate from Let'\''s Encrypt, which cannot be reached'
# Let's Encrypt is never asked from CI: its name is pointed at this host, and
# mohurd asks only public addresses, so it says why it has no certificate. The
# release is this build, signed with a throwaway key; the lines are the
# documented ones with only the version, the address and the key changed.
sudo systemctl disable --now mohurd.service >/dev/null 2>&1
sudo rm -rf /etc/mohur /var/lib/mohur /etc/systemd/system/mohurd.service
sudo systemctl daemon-reload
echo '127.0.0.1 acme-v02.api.letsencrypt.org' | sudo tee -a /etc/hosts >/dev/null
mkdir "${work}/release"
cp "${work}/mohurd" "${work}/release/mohurd_v0.0.0_linux_${arch}"
cp scripts/install.sh "${work}/release/"
(cd "${work}/release" && sha256sum install.sh "mohurd_v0.0.0_linux_${arch}" > SHA256SUMS)
sh scripts/install-lines-test.sh --install "${work}/release" mohur.ci.test --listen=127.0.0.1:8443 > "${work}/auto.out" 2>&1 \
  || { cat "${work}/auto.out" >&2; fail 'the install lines failed'; }
cat "${work}/auto.out"
grep -q 'Subscriber Agreement' "${work}/auto.out" || fail 'the install did not name the agreement'
grep -q 'It has no certificate yet. This server could not reach Let'\''s Encrypt' "${work}/auto.out" || fail 'the install did not say why there is no certificate'
sed -n 's/^ \{7\}\([A-Z2-7-]\{20,\}\)$/\1/p' "${work}/auto.out" | grep -q . || fail 'no setup code shown without a certificate'
sudo grep -qx 'MOHURD_OPTIONS=-listen 127.0.0.1:8443 -auto-cert mohur.ci.test' /etc/mohur/mohurd.conf || { sudo cat /etc/mohur/mohurd.conf >&2; fail 'the options do not ask for a certificate'; }
sudo test ! -e /etc/mohur/tls || fail 'a certificate directory without certificate files'
systemctl is-active --quiet mohurd || fail 'mohurd stopped without a certificate'
# Pasting the lines again to get the certificate says how to instead.
sh scripts/install-lines-test.sh --install "${work}/release" mohur.ci.test --listen=127.0.0.1:8443 > "${work}/again.out" 2>&1 || true
grep -q 'install refused: Mohur is already installed here, so nothing was changed' "${work}/again.out" &&
  grep -q 'sudo systemctl restart mohurd asks at once' "${work}/again.out" ||
  { cat "${work}/again.out" >&2; fail 'pasting the lines again did not say how to get the certificate'; }
echo 'install lab passed'
