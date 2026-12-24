#!/usr/bin/env bash
# Create a Fog server as a VM on a Proxmox VE host. Paste this into the
# node's shell (Proxmox web UI → node → Shell):
#
#   bash -c "$(curl -fsSL https://raw.githubusercontent.com/fogapp/fog/main/proxmox-vm.sh)"
#
# It imports Debian 13's official cloud image as the VM's disk, and cloud-init
# installs Docker and fogd on first boot, leaving Fog's setup
# waiting on :8080. With a terminal it asks once (default settings /
# advanced); without one it takes every value from the FOG_* environment
# variables below. Flags go after the pasted line, behind a --:
#
#   bash -c "$(curl -fsSL …/proxmox-vm.sh)" -- --ram 4096 --yes
#
#   ./proxmox-vm.sh --help             every parameter, its flag and env var
#   ./proxmox-vm.sh --dry-run          print the qm command and stop
#
# A VM is the fit when Fog should mount NAS shares itself or run exactly as it
# does on metal; proxmox-lxc.sh builds a lighter container that can't mount
# network shares. docs/proxmox-vm.md compares the two.
set -Eeuo pipefail

VERSION_NOTE="fog proxmox-vm"

# ---------------------------------------------------------------- output ---

if [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  BOLD=$'\033[1m'; DIM=$'\033[2m'; GRN=$'\033[32m'; YLW=$'\033[33m'
  RED=$'\033[31m'; CYN=$'\033[36m'; RST=$'\033[0m'
else
  BOLD=; DIM=; GRN=; YLW=; RED=; CYN=; RST=
fi

# Once there is a VM, what is said here is also kept in a log on the node,
# beside what the VM's console says.
LOG=""
note() { [ -z "$LOG" ] || printf '%s node  %s\n' "$(date +%T)" "$*" >> "$LOG" 2>/dev/null || true; }

msg()  { note "$*"; printf '%s  ▸%s %s\n' "$CYN" "$RST" "$*"; }
ok()   { note "$*"; printf '%s  ✔%s %s\n' "$GRN" "$RST" "$*"; }
warn() { note "$*"; printf '%s  !%s %s\n' "$YLW" "$RST" "$*" >&2; }
die()  { note "failed: $*"; printf '%s  ✗ %s%s\n' "$RED" "$*" "$RST" >&2; exit 1; }

header() {
  printf '\n   %s░░░  fog%s\n' "$BOLD" "$RST"
  printf '   %s───────────────────────────────────────────%s\n' "$DIM" "$RST"
  printf '   a new Fog server, as a VM on this node\n\n'
}

# A half-built VM is left in place on failure: the log above says what broke,
# and the serial console shows the VM's side. Nothing here deletes a VM on
# its own. The one thing always removed is the cloud-init seed, because it
# carries the passwords given to this script.
CREATED=0
on_err() {
  local rc=$? line=${1:-?}
  note "failed at line $line of proxmox-vm.sh (exit $rc): $BASH_COMMAND"
  printf '\n%s  ✗ failed at line %s (exit %s)%s\n' "$RED" "$line" "$rc" "$RST" >&2
  if [ "$CREATED" = 1 ]; then
    warn "VM $VMID was created and is left as-is:"
    warn "    qm terminal $VMID          # its serial console (Ctrl+O to leave)"
    warn "    qm destroy $VMID --purge   # discard it and start over"
  fi
  exit "$rc"
}
trap 'on_err $LINENO' ERR

# ------------------------------------------------------------ parameters ---

# VM shape.
VMID="${FOG_VMID:-}"                        # default: cluster's next free id
VM_HOSTNAME="${FOG_HOSTNAME:-fog}"          # also the .local name
VM_PASSWORD="${FOG_ROOT_PASSWORD:-}"        # empty: root has no password
DISK="${FOG_DISK:-64}"                      # GB — apps, images, backups live here
CORES="${FOG_CORES:-}"                      # default: 4, or all of a smaller node's
RAM="${FOG_RAM:-}"                          # MB; default: 8192, or half of a smaller node's
CPU="${FOG_CPU:-host}"                      # host: every feature the node's CPU has
STORAGE="${FOG_STORAGE:-}"                  # disk storage; asked/auto-picked
ISO_STORAGE="${FOG_ISO_STORAGE:-}"          # where the cloud-init seed sits briefly
IMAGE_URL="${FOG_IMAGE_URL:-https://cloud.debian.org/images/cloud/trixie/latest/debian-13-generic-amd64.qcow2}"
ONBOOT="${FOG_ONBOOT:-1}"
TAGS="${FOG_TAGS:-fog}"

# Network.
BRIDGE="${FOG_BRIDGE:-vmbr0}"
IPV4="${FOG_IPV4:-dhcp}"                    # dhcp | 192.168.1.50/24
GATEWAY="${FOG_GATEWAY:-}"                  # required with a static IPv4
IPV6="${FOG_IPV6:-none}"                    # none | auto | dhcp | <cidr>
VLAN="${FOG_VLAN:-}"
MTU="${FOG_MTU:-}"
DNS="${FOG_DNS:-}"                          # default: DHCP's, else the node's
SEARCHDOMAIN="${FOG_SEARCHDOMAIN:-}"
SSH_KEYS="${FOG_SSH_KEYS:-}"                # path to a public key file

# Fog itself.
FOG_PORT="${FOG_PORT:-8080}"
DEFAULT_SOURCE=https://github.com/fogapp/fog
SOURCE_GIVEN=0
[ -z "${FOG_SOURCE:-}${FOG_REPO_URL:-}" ] || SOURCE_GIVEN=1
FOG_SOURCE="${FOG_SOURCE:-${FOG_REPO_URL:-$DEFAULT_SOURCE}}"
FOG_BRANCH="${FOG_BRANCH:-main}"
FOG_MANIFEST_URL="${FOG_MANIFEST_URL:-}"
FOG_RAW_BASE="${FOG_RAW_BASE:-}"
FOG_TZ="${FOG_TZ:-}"                        # default: this node's timezone
FOG_ADMIN_USER="${FOG_ADMIN_USER:-}"        # set both to create the account here
FOG_ADMIN_PASSWORD="${FOG_ADMIN_PASSWORD:-}"
FOG_SERVER_NAME="${FOG_SERVER_NAME:-}"      # display name; defaults to hostname
FOG_BASE_DOMAIN="${FOG_BASE_DOMAIN:-}"      # e.g. home.example.com

ASSUME_YES="${FOG_YES:-0}"
DRY_RUN=0

usage() {
  cat <<EOF
${VERSION_NOTE} — create a Fog VM on this Proxmox VE node.

  bash -c "\$(curl -fsSL https://raw.githubusercontent.com/fogapp/fog/main/proxmox-vm.sh)" -- [flags]

Every parameter has a flag and an environment variable; anything not given is
asked for (with a terminal) or defaulted (without one).

  flag                      env var                default
  --vmid N                  FOG_VMID               next free id
  --hostname NAME           FOG_HOSTNAME           fog
  --root-password PW        FOG_ROOT_PASSWORD      (none — console login off)
  --disk GB                 FOG_DISK               64
  --cores N                 FOG_CORES              4, or all of a smaller node's
  --ram MB                  FOG_RAM                8192, or half of a smaller node's
  --cpu TYPE                FOG_CPU                host
  --storage NAME            FOG_STORAGE            local-lvm, local-zfs or local with room
  --iso-storage NAME        FOG_ISO_STORAGE        local, or another iso storage
  --image-url URL           FOG_IMAGE_URL          Debian 13 generic cloud image
  --no-onboot               FOG_ONBOOT=0           start at boot
  --tags A;B                FOG_TAGS               fog
  --bridge NAME             FOG_BRIDGE             vmbr0
  --ipv4 CIDR|dhcp          FOG_IPV4               dhcp
  --gateway IP              FOG_GATEWAY            (required if static)
  --ipv6 MODE|CIDR          FOG_IPV6               none
  --vlan TAG                FOG_VLAN               untagged
  --mtu N                   FOG_MTU                bridge default
  --dns IP                  FOG_DNS                DHCP's (static: node's)
  --searchdomain DOM        FOG_SEARCHDOMAIN       none
  --ssh-keys FILE           FOG_SSH_KEYS           none
  --port N                  FOG_PORT               8080
  --source URL              FOG_SOURCE             $FOG_SOURCE
  --branch NAME             FOG_BRANCH             main
  --manifest-url URL        FOG_MANIFEST_URL       resolved from --source
  --raw-base URL            FOG_RAW_BASE           resolved from --source
  --timezone TZ             FOG_TZ                 this node's timezone
  --admin-user NAME         FOG_ADMIN_USER         (created in the browser)
  --admin-password PW       FOG_ADMIN_PASSWORD     (created in the browser)
  --server-name NAME        FOG_SERVER_NAME        hostname
  --base-domain DOMAIN      FOG_BASE_DOMAIN        none
  --yes                     FOG_YES=1              confirm the summary
  --dry-run                                        print qm create and stop
  --help

Passing --admin-user and --admin-password creates Fog's admin account
unattended; the rest of setup is waiting when you first sign in. Passwords
given on the command line are visible in this node's process list — prefer the
env var, or leave them out and create the account in the browser.
EOF
}

# A value either came attached with = or is the next argument. optval sets
# globals rather than printing, because a $(...) call would lose the shift.
optval() {
  if [ "$HAS_VAL" = 1 ]; then OPTVAL="$VAL"; SHIFT=1
  else [ $# -ge 2 ] || die "$KEY needs a value"; OPTVAL="$2"; SHIFT=2; fi
}

while [ $# -gt 0 ]; do
  KEY="$1"; VAL=""; HAS_VAL=0; SHIFT=1; OPTVAL=""
  case "$KEY" in --*=*) VAL="${KEY#*=}"; KEY="${KEY%%=*}"; HAS_VAL=1 ;; esac
  case "$KEY" in
    --vmid)             optval "$@"; VMID="$OPTVAL" ;;
    --hostname)         optval "$@"; VM_HOSTNAME="$OPTVAL" ;;
    --root-password)    optval "$@"; VM_PASSWORD="$OPTVAL" ;;
    --disk)             optval "$@"; DISK="$OPTVAL" ;;
    --cores)            optval "$@"; CORES="$OPTVAL" ;;
    --ram|--memory)     optval "$@"; RAM="$OPTVAL" ;;
    --cpu)              optval "$@"; CPU="$OPTVAL" ;;
    --storage)          optval "$@"; STORAGE="$OPTVAL" ;;
    --iso-storage)      optval "$@"; ISO_STORAGE="$OPTVAL" ;;
    --image-url)        optval "$@"; IMAGE_URL="$OPTVAL" ;;
    --no-onboot)        ONBOOT=0 ;;
    --tags)             optval "$@"; TAGS="$OPTVAL" ;;
    --bridge)           optval "$@"; BRIDGE="$OPTVAL" ;;
    --ipv4|--ip)        optval "$@"; IPV4="$OPTVAL" ;;
    --gateway|--gw)     optval "$@"; GATEWAY="$OPTVAL" ;;
    --ipv6)             optval "$@"; IPV6="$OPTVAL" ;;
    --vlan)             optval "$@"; VLAN="$OPTVAL" ;;
    --mtu)              optval "$@"; MTU="$OPTVAL" ;;
    --dns|--nameserver) optval "$@"; DNS="$OPTVAL" ;;
    --searchdomain)     optval "$@"; SEARCHDOMAIN="$OPTVAL" ;;
    --ssh-keys)         optval "$@"; SSH_KEYS="$OPTVAL" ;;
    --port)             optval "$@"; FOG_PORT="$OPTVAL" ;;
    --source|--repo-url) optval "$@"; FOG_SOURCE="$OPTVAL"; SOURCE_GIVEN=1 ;;
    --branch)           optval "$@"; FOG_BRANCH="$OPTVAL" ;;
    --manifest-url)     optval "$@"; FOG_MANIFEST_URL="$OPTVAL" ;;
    --raw-base)         optval "$@"; FOG_RAW_BASE="$OPTVAL" ;;
    --timezone|--tz)    optval "$@"; FOG_TZ="$OPTVAL" ;;
    --admin-user)       optval "$@"; FOG_ADMIN_USER="$OPTVAL" ;;
    --admin-password)   optval "$@"; FOG_ADMIN_PASSWORD="$OPTVAL" ;;
    --server-name)      optval "$@"; FOG_SERVER_NAME="$OPTVAL" ;;
    --base-domain)      optval "$@"; FOG_BASE_DOMAIN="$OPTVAL" ;;
    --yes|-y)           ASSUME_YES=1 ;;
    --dry-run)          DRY_RUN=1 ;;
    --help|-h)          usage; exit 0 ;;
    *)                  usage >&2; die "unknown option $KEY" ;;
  esac
  shift "$SHIFT"
done

# >>> fog resolver ------------------------------------------------------------
# This block is identical in install.sh, proxmox-lxc.sh and proxmox-vm.sh
# (scripts/test-source-resolution fails if the copies differ), and it is the
# shell twin of internal/selfupdate/resolve.go: the same source shapes in
# the same order, the same signature check against the same pinned key, the
# same age limit (shellsource_test.go runs the two against each other). The
# Proxmox scripts carry it so that nothing fetched is ever executed on the
# node: they resolve and verify the release here, and take install.sh from
# it only after its sha256 matches the signed manifest.
#
# In:  SOURCE BRANCH MANIFEST_URL RAW_BASE RELEASE_KEYS ALLOW_UNSIGNED
#      ALLOW_OLD SOURCE_GIVEN DEFAULT_SOURCE WORK, and the script's die/say.
# Out: fog_normalize sets SRC SCHEME HOST OWNER REPO NSEGS; fog_resolve sets
#      MANIFEST_URL RAW_BASE MANIFEST VERSION ISSUED.
# POSIX sh, and safe under bash's set -euo pipefail. No unquoted expansion
# is ever globbed: lists are read line by line.

# A release manifest older than this is refused (resolve.go's MaxManifestAge):
# 180 days. A source that can't offer anything newer is withholding updates,
# and a fresh install must not land on a release that old.
MAX_MANIFEST_AGE=15552000

# The source is written into a systemd unit and handed to curl, so it is
# held to the characters a URL needs and nothing a unit file or a shell
# would read as syntax (resolve.go's allowedURLRune is the same set).
valid_url() {
  case "$1" in http://?*|https://?*) ;; *) return 1 ;; esac
  case "${1#*://}" in *[!]A-Za-z0-9._~:/%+=,[-]*) return 1 ;; esac
  return 0
}

# Release versions, as version.go's parseVersion and compareVersions have
# them (semver 2.0.0): vMAJOR.MINOR.PATCH[-prerelease][+build], no leading
# zeros in numbers, build metadata ignored. shellsource_test.go runs these
# against the Go over the spec's own precedence chain.
semver_valid() { # <version>
  sv_v=${1#v}
  [ "$sv_v" != "$1" ] || return 1
  sv_v=${sv_v%%+*}
  case "$sv_v" in ''|*[!0-9A-Za-z.-]*) return 1 ;; esac
  sv_core=${sv_v%%-*}
  sv_pre=""
  case "$sv_v" in *-*) sv_pre=${sv_v#*-}; [ -n "$sv_pre" ] || return 1 ;; esac
  case "$sv_core" in *.*.*.*|*..*|.*|*.) return 1 ;; *.*.*) ;; *) return 1 ;; esac
  sv_rest="$sv_core."
  while [ -n "$sv_rest" ]; do
    sv_x=${sv_rest%%.*}; sv_rest=${sv_rest#*.}
    case "$sv_x" in ''|*[!0-9]*) return 1 ;; 0) ;; 0*) return 1 ;; esac
    [ "${#sv_x}" -le 9 ] || return 1
  done
  [ -n "$sv_pre" ] || return 0
  case "$sv_pre" in .*|*.|*..*) return 1 ;; esac
  sv_rest="$sv_pre."
  while [ -n "$sv_rest" ]; do
    sv_x=${sv_rest%%.*}; sv_rest=${sv_rest#*.}
    case "$sv_x" in '') return 1 ;; *[!0-9]*) ;; 0) ;; 0*) return 1 ;; esac
  done
  return 0
}

# semver_ident_cmp <a> <b> → -1, 0 or 1: numeric identifiers as numbers,
# before any alphanumeric one; text in ASCII order.
semver_ident_cmp() {
  if [ "$1" = "$2" ]; then echo 0; return; fi
  case "$1" in *[!0-9]*) si_a=t ;; *) si_a=n ;; esac
  case "$2" in *[!0-9]*) si_b=t ;; *) si_b=n ;; esac
  if [ "$si_a" = n ] && [ "$si_b" = n ]; then
    if [ "${#1}" -lt "${#2}" ]; then echo -1; return; fi
    if [ "${#1}" -gt "${#2}" ]; then echo 1; return; fi
  elif [ "$si_a" = n ]; then echo -1; return
  elif [ "$si_b" = n ]; then echo 1; return
  fi
  if [ "$(printf '%s\n%s\n' "$1" "$2" | LC_ALL=C sort | head -n 1)" = "$1" ]; then echo -1; else echo 1; fi
}

# semver_cmp <a> <b> → -1, 0 or 1 by precedence; both must be semver_valid.
semver_cmp() {
  sc_a=${1#v}; sc_a=${sc_a%%+*}
  sc_b=${2#v}; sc_b=${sc_b%%+*}
  sc_ac=${sc_a%%-*}; sc_bc=${sc_b%%-*}
  sc_ap=""; case "$sc_a" in *-*) sc_ap=${sc_a#*-} ;; esac
  sc_bp=""; case "$sc_b" in *-*) sc_bp=${sc_b#*-} ;; esac
  for _ in 1 2 3; do
    sc_x=${sc_ac%%.*}; sc_y=${sc_bc%%.*}
    sc_ac=${sc_ac#*.}; sc_bc=${sc_bc#*.}
    if [ "$sc_x" -lt "$sc_y" ]; then echo -1; return; fi
    if [ "$sc_x" -gt "$sc_y" ]; then echo 1; return; fi
  done
  if [ "$sc_ap" = "$sc_bp" ]; then echo 0; return; fi
  if [ -z "$sc_ap" ]; then echo 1; return; fi
  if [ -z "$sc_bp" ]; then echo -1; return; fi
  sc_ap="$sc_ap."; sc_bp="$sc_bp."
  while [ -n "$sc_ap" ] && [ -n "$sc_bp" ]; do
    sc_x=${sc_ap%%.*}; sc_ap=${sc_ap#*.}
    sc_y=${sc_bp%%.*}; sc_bp=${sc_bp#*.}
    sc_c=$(semver_ident_cmp "$sc_x" "$sc_y")
    if [ "$sc_c" != 0 ]; then echo "$sc_c"; return; fi
  done
  if [ -z "$sc_ap" ] && [ -z "$sc_bp" ]; then echo 0
  elif [ -z "$sc_ap" ]; then echo -1
  else echo 1
  fi
}

# Normalized exactly as resolve.go's parseSource: lower-case host, empty path
# segments collapsed, no trailing slash.
fog_normalize() {
  valid_url "$SOURCE" || die "the source (FOG_SOURCE, --source) must be an http:// or https:// URL without spaces, quotes, ?, # or @ (got '$SOURCE')."
  [ -z "$MANIFEST_URL" ] || valid_url "$MANIFEST_URL" || die "'$MANIFEST_URL' isn't a URL fog will use (FOG_MANIFEST_URL)."
  [ -z "$RAW_BASE" ] || valid_url "$RAW_BASE" || die "'$RAW_BASE' isn't a URL fog will use (FOG_RAW_BASE)."
  case "$BRANCH" in
    ''|/*|-*|*..*|*[!A-Za-z0-9._/-]*) die "branch '$BRANCH' isn't a branch name fog will use." ;;
  esac
  SCHEME=${SOURCE%%://*}
  fog_rest=${SOURCE#*://}
  HOST=$(printf '%s' "${fog_rest%%/*}" | tr 'A-Z' 'a-z')
  [ -n "$HOST" ] || die "the source names no host (got '$SOURCE')."
  case "$fog_rest" in
    */*) fog_path=$(printf '%s' "${fog_rest#*/}" | tr -s '/' | sed -e 's|^/||' -e 's|/$||') ;;
    *) fog_path="" ;;
  esac
  SRC="$SCHEME://$HOST${fog_path:+/$fog_path}"
  OWNER=$(printf '%s' "$fog_path" | cut -d/ -f1)
  REPO=$(printf '%s' "$fog_path" | cut -d/ -f2)
  NSEGS=$(printf '%s\n' "$fog_path" | awk -F/ '{print ($1 == "" ? 0 : NF)}')
}

# Each candidate is "<manifest url>|<raw base>": one guess at how this host
# lays out files, paired with where repo-relative files would live under the
# same guess. They are tried in order and the first manifest that fetches
# and verifies decides both — the same list, in the same order, as
# resolve.go's candidates(), because a URL alone can't tell a repo apart
# from a directory.
candidates() {
  case "$SRC" in
    *latest.json) echo "$SRC|${SRC%/*}"; return ;;
  esac
  if [ "$NSEGS" -ge 2 ]; then
    case "$HOST" in
      github.com|www.github.com)
        # Only the release: its manifest is the relative one release.sh signs
        # for the release directory. The repo's committed release/latest.json
        # names the host the release was cut on, which a GitHub install may
        # not reach — or may reach as something else.
        echo "$SRC/releases/latest/download/latest.json|https://raw.githubusercontent.com/$OWNER/$REPO/$BRANCH"
        ;;
      *gitlab*)
        echo "$SRC/-/raw/$BRANCH/release/latest.json|$SRC/-/raw/$BRANCH"
        ;;
      *)
        # Gitea/Forgejo, and the default assumption for anything unknown.
        echo "$SRC/raw/branch/$BRANCH/release/latest.json|$SRC/raw/branch/$BRANCH"
        ;;
    esac
  fi
  echo "$SRC/latest.json|$SRC"
}

# Any download: http(s) only, failing on an HTTP error, bounded in size —
# and in patience: a transfer that moves under 1 KiB/s for a minute is a
# dead link, not a slow one, and fails instead of hanging the install.
fetch() { # <url> <file> <max bytes>
  curl -fsSL --proto '=http,https' --proto-redir '=http,https' --connect-timeout 15 \
    --speed-limit 1024 --speed-time 60 \
    --max-filesize "$3" -o "$2" "$1"
}

sha256_of() {
  { sha256sum "$1" 2>/dev/null || shasum -a 256 "$1" 2>/dev/null; } | awk '{print $1}'
}

# An openssl that knows ed25519 (OpenSSL 1.1.1+; macOS's LibreSSL doesn't).
OPENSSL=""
find_openssl() {
  fog_n=0
  for fog_k in $RELEASE_KEYS; do
    fog_n=$((fog_n + 1))
    printf -- '-----BEGIN PUBLIC KEY-----\n%s\n-----END PUBLIC KEY-----\n' "$fog_k" > "$WORK/key$fog_n.pem"
  done
  [ "$fog_n" -gt 0 ] || return 1
  for fog_o in openssl /opt/homebrew/bin/openssl /opt/homebrew/opt/openssl@3/bin/openssl /usr/local/opt/openssl@3/bin/openssl; do
    command -v "$fog_o" >/dev/null 2>&1 || continue
    if "$fog_o" pkey -pubin -in "$WORK/key1.pem" -noout >/dev/null 2>&1; then
      OPENSSL=$fog_o
      return 0
    fi
  done
  return 1
}

# verify_manifest <manifest file> <signature file>: the signature is base64
# of an ed25519 signature over the manifest's exact bytes.
verify_manifest() {
  base64 -d < "$2" > "$WORK/sig.bin" 2>/dev/null || return 1
  [ "$(wc -c < "$WORK/sig.bin" | tr -d ' ')" = 64 ] || return 1
  fog_i=0
  while [ -f "$WORK/key$((fog_i + 1)).pem" ]; do
    fog_i=$((fog_i + 1))
    if "$OPENSSL" pkeyutl -verify -pubin -inkey "$WORK/key$fog_i.pem" -rawin -in "$1" -sigfile "$WORK/sig.bin" >/dev/null 2>&1; then
      return 0
    fi
  done
  return 1
}

# try_manifest <url>: fetch it and its .sig; succeed only for a verified,
# recent release manifest. WHY says what was wrong with the last one tried.
WHY=""
try_manifest() {
  rm -f "$WORK/latest.json" "$WORK/latest.json.sig"
  if ! fetch "$1" "$WORK/latest.json" 1048576 2>/dev/null; then WHY="not found"; return 1; fi
  if ! grep -q '"version"' "$WORK/latest.json"; then WHY="not a release manifest"; return 1; fi
  if [ "$ALLOW_UNSIGNED" != 1 ]; then
    if ! fetch "$1.sig" "$WORK/latest.json.sig" 4096 2>/dev/null; then WHY="unsigned (no latest.json.sig beside it)"; return 1; fi
    if ! verify_manifest "$WORK/latest.json" "$WORK/latest.json.sig"; then WHY="signature doesn't match fog's release key"; return 1; fi
  fi
  # The issue date is inside the signed bytes, so it can't be moved.
  fog_iss=$(tr -d ' \t\r\n' < "$WORK/latest.json" | sed -n 's/.*"issued_at":\([0-9]\{1,12\}\)[,}].*/\1/p')
  [ "$ALLOW_OLD" != 1 ] || return 0
  if [ -z "$fog_iss" ]; then WHY="undated (made before releases carried issued_at)"; return 1; fi
  fog_age=$(( $(date +%s) - fog_iss ))
  if [ "$fog_age" -gt "$MAX_MANIFEST_AGE" ]; then
    WHY="issued $((fog_age / 86400)) days ago, past the 180-day limit"
    return 1
  fi
  return 0
}

# fog_resolve: the release manifest for the source, verified. Prints what it
# tried and returns 1 when nothing qualifies.
fog_resolve() {
  case "$SRC" in
    *latest.json) [ -n "$MANIFEST_URL" ] || MANIFEST_URL="$SRC" ;;
  esac
  if [ -n "$MANIFEST_URL" ]; then
    if ! try_manifest "$MANIFEST_URL"; then
      echo "fog: no usable release manifest at $MANIFEST_URL ($WHY)." >&2
      return 1
    fi
    [ -n "$RAW_BASE" ] || RAW_BASE="${MANIFEST_URL%/*}"
  else
    fog_found=""
    fog_tried=""
    fog_cands=$(candidates)
    while IFS= read -r fog_c; do
      if try_manifest "${fog_c%%|*}"; then
        fog_found=1; MANIFEST_URL="${fog_c%%|*}"
        [ -n "$RAW_BASE" ] || RAW_BASE=${fog_c#*|}
        break
      fi
      fog_tried="$fog_tried
fog:   ${fog_c%%|*} ($WHY)"
    done <<EOF
$fog_cands
EOF
    if [ -z "$fog_found" ]; then
      echo "fog: no release manifest found under $SRC. Tried:$fog_tried" >&2
      return 1
    fi
  fi
  MANIFEST=$(tr -d ' \t\r\n' < "$WORK/latest.json")
  VERSION=$(printf '%s' "$MANIFEST" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')
  ISSUED=$(printf '%s' "$MANIFEST" | sed -n 's/.*"issued_at":\([0-9]\{1,12\}\)[,}].*/\1/p')
  semver_valid "$VERSION" || die "$MANIFEST_URL names version '$VERSION', which isn't a release version."
}

# artifact <key> → "<url> <sha256>", the url made absolute. Relative names
# resolve against the manifest's own URL, so a release directory can be
# copied to any host and nothing inside it needs rewriting.
artifact() {
  fog_key=$(printf '%s' "$1" | sed 's/[.]/\\./g')
  fog_url=$(printf '%s' "$MANIFEST" | sed -n "s/.*\"$fog_key\":{\"url\":\"\([^\"]*\)\",\"sha256\":\"[0-9a-f]\{64\}\"}.*/\1/p")
  fog_sha=$(printf '%s' "$MANIFEST" | sed -n "s/.*\"$fog_key\":{\"url\":\"[^\"]*\",\"sha256\":\"\([0-9a-f]\{64\}\)\"}.*/\1/p")
  [ -n "$fog_url" ] && [ -n "$fog_sha" ] || return 1
  case "$fog_url" in
    http://*|https://*) valid_url "$fog_url" || return 1 ;;
    *[!A-Za-z0-9._-]*) return 1 ;;
    *) fog_url="${MANIFEST_URL%/*}/$fog_url" ;;
  esac
  printf '%s %s\n' "$fog_url" "$fog_sha"
}

# Where an artifact may be fetched from, in the updater's order
# (selfupdate.go's fetchArtifact): the manifest's URL; the same path on the
# source's own origin (a git host names its links by its configured root,
# which this network may reach only by IP); for a GitHub source, the file in
# that repo's release of this version (a committed manifest that names
# another host's downloads still installs from GitHub); the file beside the
# manifest (a mirror serving a manifest whose URLs still name the original
# host). The sha256 decides whether what came back is the artifact,
# wherever it was.
artifact_urls() { # <url>
  printf '%s\n' "$1"
  case "$1" in "$SCHEME://$HOST/"*) ;; *) printf '%s\n' "$SCHEME://$HOST/${1#*://*/}" ;; esac
  case "$HOST" in
    github.com|www.github.com)
      [ "$NSEGS" -lt 2 ] || [ -z "${VERSION:-}" ] \
        || printf '%s\n' "https://github.com/$OWNER/$REPO/releases/download/$VERSION/${1##*/}" ;;
  esac
  [ "${MANIFEST_URL%/*}/${1##*/}" = "$1" ] || printf '%s\n' "${MANIFEST_URL%/*}/${1##*/}"
}

# fog_get <"url sha"> <dest> <max bytes>: the file, checked against the
# manifest; a file that doesn't match is never left at dest.
fog_get() {
  fog_gurl=${1% *}; fog_gsha=${1#* }
  fog_alts=$(artifact_urls "$fog_gurl")
  fog_why=""
  # A location that answers with the wrong bytes (another server where the
  # manifest's host used to be, a captive portal) is passed over like one
  # that doesn't answer; only the manifest's sha256 is ever accepted.
  while IFS= read -r fog_u; do
    if fetch "$fog_u" "$2" "$3" 2>/dev/null; then
      if [ "$(sha256_of "$2")" = "$fog_gsha" ]; then
        return 0
      fi
      rm -f "$2"
      fog_why="$fog_why
fog:   $fog_u (not the manifest's sha256)"
    else
      fog_why="$fog_why
fog:   $fog_u (no answer)"
    fi
  done <<EOF
$fog_alts
EOF
  die "no download of ${fog_gurl##*/} matches the manifest — refusing to install it. Tried:$fog_why"
}

# fog_reachable <url>: the first of its artifact_urls that answers, else the
# url itself — the host a download will really come from.
fog_reachable() {
  fog_alts=$(artifact_urls "$1")
  while IFS= read -r fog_u; do
    if curl -fsS --proto '=http,https' --connect-timeout 10 -r 0-0 -o /dev/null "$fog_u" 2>/dev/null; then
      printf '%s\n' "$fog_u"
      return 0
    fi
  done <<EOF
$fog_alts
EOF
  printf '%s\n' "$1"
}

# Said whenever nothing resolves and nobody chose the source: the default is
# fog's public releases, and someone installing from elsewhere needs to know
# which knob points there.
default_source_hint() {
  [ "$SOURCE_GIVEN" != 1 ] || return 0
  cat >&2 <<EOF
fog: No source was given, so this used fog's public releases at
fog: $DEFAULT_SOURCE. If you install fog from somewhere else (your own
fog: mirror, a fork, a server on your network), point FOG_SOURCE (the Proxmox
fog: scripts: --source) at it:
fog:   curl -fsSL <that place>/install.sh | FOG_SOURCE=<that place> sh
fog: (docs/hosting-the-source.md lists every shape a source can take.)
EOF
}
# <<< fog resolver ------------------------------------------------------------

# ------------------------------------------------------- where fog lives ---

# Source resolution itself is the resolver block near the top of this
# script (docs/hosting-the-source.md is the contract). These turn its
# failures into what to change on the node.
url_host() {  # <url> → its hostname, no scheme, port, or path
  printf '%s' "$1" | sed -e 's|^[a-zA-Z][a-zA-Z0-9+.-]*://||' -e 's|[:/].*||'
}

# The node's IPv4 address for a name, from whatever told the node — DNS or its
# own /etc/hosts. Empty when the node can't resolve it either.
node_addr() {  # <host>
  getent ahostsv4 "$1" 2>/dev/null | awk 'NR==1 {print $1}'
}

# Why a source host can't be used, in terms of what to change. The usual
# cause is a .lan name only the LAN's own resolver knows, on a node that was
# set up pointing at the router or a public resolver.
unresolvable_hint() {  # <host>
  cat <<EOF
     this node can't resolve '$1'. Either:
       · point the node at the resolver that knows it (Datacenter → node →
         System → DNS), or
       · add it to the node's /etc/hosts:  echo '<ip> $1' >> /etc/hosts
     The VM is given the same answer, so fixing it here fixes both.
EOF
}

# --------------------------------------------------------- the cloud seed ---

# Everything the VM needs on first boot travels as a NoCloud seed: a small
# ISO labelled "cidata" holding these three files. Building it here rather
# than through Proxmox's own cloud-init drive means no snippets storage to
# enable, and the seed can be deleted the moment the install is done — it
# carries the passwords. Each file is written by a function so
# scripts/test-proxmox-vm-seed can check them without a Proxmox node.

seed_meta_data() {  # <dir>
  printf 'instance-id: fog-%s-%s\nlocal-hostname: %s\n' "$VMID" "$(date +%s)" "$VM_HOSTNAME" > "$1/meta-data"
}

# Netplan v2, matched by MAC so the name the kernel picks doesn't matter.
# In lower case: Proxmox writes a MAC in capitals, the kernel doesn't, and
# cloud-init compares the two as text. It would find no such card, give up on
# the network config, and leave the VM without a network.
seed_network_config() {  # <dir> <mac>
  local d=$1 mac; mac=$(printf '%s' "$2" | tr 'A-Z' 'a-z')
  {
    echo 'version: 2'
    echo 'ethernets:'
    echo '  eth0:'
    echo '    match:'
    echo "      macaddress: \"$mac\""
    echo '    set-name: eth0'
    if [ "$IPV4" = dhcp ]; then
      echo '    dhcp4: true'
    fi
    case "$IPV6" in
      none) ;;
      dhcp) echo '    dhcp6: true' ;;
      auto) echo '    accept-ra: true' ;;
    esac
    if [ "$IPV4" != dhcp ] || { [ "$IPV6" != none ] && [ "$IPV6" != dhcp ] && [ "$IPV6" != auto ]; }; then
      echo '    addresses:'
      [ "$IPV4" = dhcp ] || echo "      - \"$IPV4\""
      case "$IPV6" in none|dhcp|auto) ;; *) echo "      - \"$IPV6\"" ;; esac
    fi
    if [ "$IPV4" != dhcp ]; then
      echo '    routes:'
      echo '      - to: default'
      echo "        via: \"$GATEWAY\""
    fi
    [ -z "$MTU" ] || echo "    mtu: $MTU"
    if [ -n "$DNS" ] || [ -n "$SEARCHDOMAIN" ]; then
      echo '    nameservers:'
      [ -z "$DNS" ]          || echo "      addresses: [\"$DNS\"]"
      [ -z "$SEARCHDOMAIN" ] || echo "      search: [\"$SEARCHDOMAIN\"]"
    fi
  } > "$d/network-config"
}

# Every file goes in base64, so no value — a password, a key, a script —
# can break the YAML around it.
seed_user_data() {  # <dir> <install.sh> <env file> <setup script>
  local d=$1
  b64() { base64 -w0 < "$1"; }
  cat > "$d/user-data" <<EOF
#cloud-config
users: []
disable_root: false
ssh_pwauth: false
write_files:
  - path: /root/fog-install.sh
    permissions: '0700'
    encoding: b64
    content: $(b64 "$2")
  - path: /root/fog-vm.env
    permissions: '0600'
    encoding: b64
    content: $(b64 "$3")
  - path: /root/fog-vm-setup.sh
    permissions: '0700'
    encoding: b64
    content: $(b64 "$4")
runcmd:
  - [bash, /root/fog-vm-setup.sh]
EOF
}

seed_env() {  # <file> <pins>
  {
    printf 'FOG_SOURCE=%q\n'          "$FOG_SOURCE"
    printf 'FOG_BRANCH=%q\n'          "$FOG_BRANCH"
    printf 'FOG_MANIFEST_URL=%q\n'    "$FOG_MANIFEST_URL"
    printf 'FOG_RAW_BASE=%q\n'        "$FOG_RAW_BASE"
    printf 'FOG_RELEASE_KEYS=%q\n'    "${FOG_RELEASE_KEYS:-}"
    printf 'FOG_ALLOW_UNSIGNED=%q\n'  "${FOG_ALLOW_UNSIGNED:-0}"
    printf 'FOG_PORT=%q\n'            "$FOG_PORT"
    printf 'FOG_TZ=%q\n'              "$FOG_TZ"
    printf 'FOG_ADMIN_USER=%q\n'      "$FOG_ADMIN_USER"
    printf 'FOG_ADMIN_PASSWORD=%q\n'  "$FOG_ADMIN_PASSWORD"
    printf 'FOG_SERVER_NAME=%q\n'     "${FOG_SERVER_NAME:-$VM_HOSTNAME}"
    printf 'FOG_BASE_DOMAIN=%q\n'     "$FOG_BASE_DOMAIN"
    printf 'ROOT_PASSWORD=%q\n'       "$VM_PASSWORD"
    printf 'SSH_KEYS_B64=%q\n'        "$([ -z "$SSH_KEYS" ] || base64 -w0 < "$SSH_KEYS")"
    printf 'PIN_HOSTS=%q\n'           "$2"
  } > "$1"
}

# Runs inside the VM, from cloud-init's runcmd: the guest agent first (it is
# how the node watches the rest), then Debian prep, Docker, and Fog's own
# install.sh — the same script an existing Linux server would be given.
# Progress goes to /var/lib/fog-setup/{status,step}, which the node reads
# through the agent; the full log is /var/log/fog-setup.log.
seed_setup_script() {  # <file>
  cat > "$1" <<'GUEST_EOF'
#!/usr/bin/env bash
set -Eeuo pipefail
STATE=/var/lib/fog-setup
mkdir -p "$STATE"
exec >>/var/log/fog-setup.log 2>&1
echo running > "$STATE/status"
# The serial console is all the node can hear until the guest agent is up, so
# each step, and a failure, is said there too.
tell() { { printf '\r\nfog-setup: %s\r\n' "$*" > /dev/ttyS0; } 2>/dev/null || true; }
REASON=""  # said instead of the line that failed, where that explains nothing
trap 'why="${REASON:-line $LINENO: $BASH_COMMAND}"; echo "$why" > "$STATE/error"; echo failed > "$STATE/status"; tell "failed at $why"; tail -n 12 /var/log/fog-setup.log 2>/dev/null | while IFS= read -r l; do tell "| $l"; done' ERR
. /root/fog-vm.env
rm -f /root/fog-vm.env
export DEBIAN_FRONTEND=noninteractive

step() { printf '%s\n' "$*" > "$STATE/step"; printf '  ▸ %s\n' "$*"; tell "$*"; }

# A step that hangs says nothing, so until this script ends, what usually
# explains a hang is checked and said every half minute.
check() {
  local addr gw dns=no web=no last
  addr=$(ip -4 -o addr show scope global 2>/dev/null | awk '{print $4; exit}')
  gw=$(ip -4 route show default 2>/dev/null | awk '{print $3; exit}')
  if timeout 5 getent ahosts deb.debian.org >/dev/null 2>&1; then dns=yes; fi
  if timeout 5 bash -c ': < /dev/tcp/deb.debian.org/80' 2>/dev/null; then web=yes; fi
  last=$(tail -n 1 /var/log/fog-setup.log 2>/dev/null | cut -c1-160)
  tell "check: address ${addr:-none}, gateway ${gw:-none}, finds deb.debian.org: $dns, reaches it: $web, last log line: $last"
}
(
  trap - ERR; set +eE
  while sleep 30; do
    kill -0 $$ 2>/dev/null && [ "$(cat "$STATE/status")" = running ] || exit 0
    check
  done
) &

# Everything from here is downloaded. apt only warns when it can't reach
# anything, then fails on a package it "can't locate", so say it plainly.
step "waiting for the network"
online() { timeout 5 getent ahosts deb.debian.org >/dev/null 2>&1; }
for _ in $(seq 1 12); do online && break; sleep 5; done
if ! online; then
  ip -br addr; ip route; grep -v '^#' /etc/resolv.conf || true
  if [ -z "$(ip -4 -o addr show scope global)" ]; then
    REASON="this VM has no network address: check the bridge, the VLAN, and that DHCP answers there"
  else
    REASON="this VM has an address but can't look up deb.debian.org: check its gateway and DNS"
  fi
  false
fi

step "installing the guest agent"
apt-get update -q
apt-get install -y -q --no-install-recommends qemu-guest-agent
systemctl start qemu-guest-agent

# Names the node resolved and this VM's DNS doesn't know (a .lan name in the
# node's /etc/hosts, say) get the node's answer — the same fix the LXC path
# applies. cloud-init is disabled below, so nothing rewrites the file later.
set -- $PIN_HOSTS
while [ $# -ge 2 ]; do
  if ! getent hosts "$2" >/dev/null 2>&1; then
    printf '%s %s\n' "$1" "$2" >> /etc/hosts
    echo "pinned $2 to $1 in /etc/hosts" >> "$STATE/pinned"
  fi
  shift 2
done

if [ -n "$ROOT_PASSWORD" ]; then
  printf 'root:%s\n' "$ROOT_PASSWORD" | chpasswd
fi
if [ -n "$SSH_KEYS_B64" ]; then
  install -d -m 0700 /root/.ssh
  printf '%s' "$SSH_KEYS_B64" | base64 -d >> /root/.ssh/authorized_keys
  chmod 0600 /root/.ssh/authorized_keys
fi

step "installing base packages"
apt-get install -y -q --no-install-recommends \
  ca-certificates curl gnupg jq git sudo openssh-server \
  avahi-daemon libnss-mdns tzdata nano less ffmpeg
[ -z "$FOG_TZ" ] || timedatectl set-timezone "$FOG_TZ" || true

# Logs must never be the reason the disk fills — same cap the USB image ships.
install -d -m 0755 /etc/systemd/journald.conf.d
cat > /etc/systemd/journald.conf.d/10-fog-caps.conf <<'EOF'
[Journal]
SystemMaxUse=200M
MaxRetentionSec=1month
EOF
systemctl restart systemd-journald || true

step "installing Docker"
install -d -m 0755 /etc/apt/keyrings
curl -fsSL --proto '=https' https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
# Docker's published signing key, by fingerprint: the key file is fetched
# over HTTPS from the same host as the packages, so pinning it means a
# compromise of that host alone can't hand this machine another key.
DOCKER_FPR=9DC858229FC7DD38854AE2D88D81803C0EBFCD88
GOT_FPR=$(gpg --show-keys --with-colons /etc/apt/keyrings/docker.asc 2>/dev/null | awk -F: '$1=="fpr" {print $10; exit}')
if [ "$GOT_FPR" != "$DOCKER_FPR" ]; then
  echo "fog: download.docker.com served an apt key with fingerprint '$GOT_FPR', not Docker's $DOCKER_FPR — refusing it." >&2
  exit 1
fi
chmod a+r /etc/apt/keyrings/docker.asc
. /etc/os-release
printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian %s stable\n' \
  "$(dpkg --print-architecture)" "$VERSION_CODENAME" > /etc/apt/sources.list.d/docker.list
apt-get update -q
apt-get install -y -q docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin >/dev/null

# The same daemon.json the USB image ships (imaging/overlay/target/etc/
# docker/daemon.json — log caps so app logs can never fill the disk). Keep
# it identical to that file.
cat > /etc/docker/daemon.json <<'EOF'
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" }
}
EOF
systemctl enable docker >/dev/null 2>&1
systemctl restart docker
for _ in $(seq 1 30); do docker info >/dev/null 2>&1 && break; sleep 1; done
docker info >/dev/null 2>&1

step "installing fogd"
FOG_SOURCE="$FOG_SOURCE" FOG_BRANCH="$FOG_BRANCH" \
  FOG_MANIFEST_URL="$FOG_MANIFEST_URL" FOG_RAW_BASE="$FOG_RAW_BASE" \
  FOG_RELEASE_KEYS="$FOG_RELEASE_KEYS" FOG_ALLOW_UNSIGNED="$FOG_ALLOW_UNSIGNED" \
  sh /root/fog-install.sh
rm -f /root/fog-install.sh

# install.sh's unit listens on :8080; a different port is a drop-in over
# both the socket that holds the port and the service, so the unit files
# themselves stay the repo's one copy. fogd stops first: the socket can't
# move while fogd serves on it.
if [ "$FOG_PORT" != "8080" ]; then
  install -d -m 0755 /etc/systemd/system/fogd.service.d /etc/systemd/system/fogd.socket.d
  printf '[Service]\nEnvironment=FOG_LISTEN=:%s\n' "$FOG_PORT" \
    > /etc/systemd/system/fogd.service.d/10-listen.conf
  printf '[Socket]\nListenStream=\nListenStream=%s\n' "$FOG_PORT" \
    > /etc/systemd/system/fogd.socket.d/10-listen.conf
  systemctl daemon-reload
  # Stop the socket too: left listening, a request restarts fogd before
  # the socket's restart, which then refuses ("service already active").
  systemctl stop fogd.socket fogd
  systemctl start fogd.socket
  systemctl start fogd
fi

systemctl enable --now avahi-daemon >/dev/null 2>&1 || true
systemctl enable --now ssh >/dev/null 2>&1 || true

step "waiting for fogd"
for _ in $(seq 1 60); do
  curl -fsS "http://127.0.0.1:$FOG_PORT/api/setup/status" >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS "http://127.0.0.1:$FOG_PORT/api/setup/status" > "$STATE/fogd-status"

if [ -n "$FOG_ADMIN_USER" ] && [ -n "$FOG_ADMIN_PASSWORD" ]; then
  step "creating the Fog admin account"
  BODY=$(jq -nc --arg u "$FOG_ADMIN_USER" --arg p "$FOG_ADMIN_PASSWORD" \
                --arg n "$FOG_SERVER_NAME" --arg d "$FOG_BASE_DOMAIN" \
    '{username:$u, password:$p}
     + (if $n == "" then {} else {serverName:$n} end)
     + (if $d == "" then {} else {baseDomain:$d} end)')
  curl -fsS -X POST -H 'content-type: application/json' \
    --data-binary "$BODY" "http://127.0.0.1:$FOG_PORT/api/setup" >/dev/null
fi

# Its work is done: from here the network config it wrote stays as written,
# and a later boot without the seed can't fall back to a different one.
touch /etc/cloud/cloud-init.disabled
rm -f /root/fog-vm-setup.sh

# cloud-init keeps the user-data it ran — the env file with the admin and
# root passwords, base64 but not secret — in its instance cache
# (user-data.txt*, obj.pkl, vendor-data*) and its logs. The seed ISO is
# deleted by the node; these copies are deleted here. This script runs
# inside cloud-init's final stage, which can still write its cache after
# runcmd, so the same scrub runs again once cloud-final.service is done.
# (scrub_cloud_init is its own function so scripts/test-proxmox-vm-seed can
# run it against a scratch tree.)
scrub_cloud_init() { # [root]
  r="${1:-}"
  if [ -z "$r" ]; then cloud-init clean --logs --seed >/dev/null 2>&1 || true; fi
  rm -rf "$r/var/lib/cloud/instance" "$r/var/lib/cloud/instances" "$r/var/lib/cloud/seed" \
    "$r/var/lib/cloud/data/user-data"* "$r/var/lib/cloud/data/vendor-data"*
  rm -f "$r/var/log/cloud-init.log"* "$r/var/log/cloud-init-output.log"*
}
scrub_cloud_init
# --no-block: this runs inside cloud-final, so waiting for the job would wait
# for ourselves.
systemd-run --no-block --unit=fog-cloud-init-scrub --collect --property=After=cloud-final.service \
  sh -c 'cloud-init clean --logs --seed >/dev/null 2>&1 || true; rm -rf /var/lib/cloud/instance /var/lib/cloud/instances /var/lib/cloud/seed; rm -f /var/log/cloud-init.log* /var/log/cloud-init-output.log*' \
  >/dev/null 2>&1 || true
echo ok > "$STATE/status"
GUEST_EOF
}

# The seed ISO holds the passwords: created 0600 from its first byte (umask
# 077), never chmod'ed after a window in which any local user could read it.
seed_iso() {  # <iso path> <seed dir>
  (umask 077; genisoimage -quiet -output "$1" -volid cidata -joliet -rock \
    "$2/user-data" "$2/meta-data" "$2/network-config")
  chmod 0600 "$1"
}

# The test seam stops here: everything below talks to Proxmox.
[ "${FOG_VM_SEED_FUNCTIONS_ONLY:-0}" != 1 ] || return 0 2>/dev/null || exit 0

# -------------------------------------------------------------- preflight ---

header

[ "$(id -u)" -eq 0 ] || die "run this as root on the Proxmox node."
command -v pveversion >/dev/null 2>&1 || \
  die "this doesn't look like a Proxmox VE host (no pveversion). Run it in the node's shell."
for b in qm pvesm genisoimage perl sha512sum; do
  command -v "$b" >/dev/null 2>&1 || die "$b is missing — is this a full PVE install?"
done

PVE_VER="$(pveversion | sed -n 's|^pve-manager/\([0-9.]*\).*|\1|p')"
case "${PVE_VER%%.*}" in
  8|9) ;;
  *) warn "untested on Proxmox VE ${PVE_VER:-unknown} — this script targets 8.x and 9.x." ;;
esac

[ "$(dpkg --print-architecture)" = amd64 ] || \
  die "this script builds amd64 VMs; on this node use proxmox-lxc.sh instead."

INTERACTIVE=0
if [ -t 0 ] && [ -t 1 ] && command -v whiptail >/dev/null 2>&1; then INTERACTIVE=1; fi

# ------------------------------------------------------- storage discovery ---

# `pvesm status -content X` lists only storages that can hold that content —
# picking from it is how a wrong answer becomes impossible rather than a later
# error from qm.
storages_for() {
  pvesm status -content "$1" 2>/dev/null | awk 'NR>1 && $3=="active" {print $1}'
}

storage_free() {  # <storage> → whole GB free on it
  pvesm status -storage "$1" 2>/dev/null | awk 'NR==2 {printf "%d", $6/1048576}' || true
}

# Sets PICKED. Like optval, it deliberately isn't a subshell: a die() in
# $(...) would surface as an "error at line N" instead of its own message.
# A name that was given is checked; otherwise the conventional local storages
# come first, then whichever has the most free, among those with room.
pick_storage() {  # <content> <GB needed> <given>
  local content=$1 need=$2 chosen=$3 list s free most=-1
  list=$(storages_for "$content")
  [ -n "$list" ] || die "no active storage on this node accepts '$content' content."
  if [ -n "$chosen" ]; then
    printf '%s\n' "$list" | grep -qx -- "$chosen" || \
      die "storage '$chosen' is not active or doesn't accept '$content' content. Available: $(printf '%s' "$list" | tr '\n' ' ')"
    PICKED="$chosen"; return
  fi
  for s in local-lvm local-zfs local; do
    printf '%s\n' "$list" | grep -qx -- "$s" || continue
    free=$(storage_free "$s")
    if [ "${free:-0}" -ge "$need" ]; then PICKED="$s"; return; fi
  done
  while read -r s; do
    free=$(storage_free "$s"); free=${free:-0}
    if [ "$free" -gt "$most" ]; then most=$free; PICKED="$s"; fi
  done <<< "$list"
}

# The advanced dialog's question, when there is more than one answer.
ask_storage() {  # <content> <prompt> <preselected>
  local content=$1 prompt=$2 list menu=() s
  PICKED=$3
  list=$(storages_for "$content")
  [ "$(printf '%s\n' "$list" | wc -l)" -gt 1 ] || return 0
  while read -r s; do
    menu+=("$s" "$(pvesm status -storage "$s" | awk 'NR>1 {printf "%s, %.0f GB free", $2, $6/1048576}')")
  done <<< "$list"
  PICKED=$(whiptail --backtitle "fog" --title "$prompt" --default-item "$PICKED" --menu "$prompt" 16 70 6 \
    "${menu[@]}" 3>&1 1>&2 2>&3) || die "cancelled."
}

# ------------------------------------------------------------ the wizard ---

next_vmid() {
  local id
  id=$(pvesh get /cluster/nextid 2>/dev/null | tr -dc '0-9') || true
  [ -n "$id" ] || { id=100; while qm status "$id" >/dev/null 2>&1 || pct status "$id" >/dev/null 2>&1; do id=$((id+1)); done; }
  printf '%s' "$id"
}

ask() {  # <varname> <prompt> [default]
  local var=$1 prompt=$2 def=${3:-} out
  out=$(whiptail --backtitle "fog" --title "Fog VM" --inputbox "$prompt" 10 70 "$def" 3>&1 1>&2 2>&3) \
    || die "cancelled."
  printf -v "$var" '%s' "$out"
}

[ -n "$VMID" ] || VMID=$(next_vmid)
[ -n "$FOG_TZ" ] || FOG_TZ=$(timedatectl show -p Timezone --value 2>/dev/null || echo UTC)

# Sizes nobody chose are fitted to the node: Proxmox won't start a VM with
# more cores than the node has, and a small node given over to one VM runs
# out of memory.
NODE_CORES=$(nproc 2>/dev/null || echo 0)
NODE_RAM=$(awk '$1=="MemTotal:" {printf "%d", $2/1024}' /proc/meminfo 2>/dev/null || true)
NODE_RAM=${NODE_RAM:-0}
if [ -z "$CORES" ]; then
  CORES=4
  if [ "$NODE_CORES" -gt 0 ] && [ "$NODE_CORES" -lt 4 ]; then CORES=$NODE_CORES; fi
fi
if [ -z "$RAM" ]; then
  RAM=8192
  # A "16 GB" machine reports a little less, and still gets the full 8.
  if [ "$NODE_RAM" -gt 0 ] && [ "$NODE_RAM" -lt 15000 ]; then
    RAM=$((NODE_RAM / 2 / 512 * 512))
    [ "$RAM" -ge 2048 ] || RAM=2048
  fi
fi
printf '%s' "$DISK" | grep -Eq '^[0-9]+$' || die "disk size must be a whole number of GB."
pick_storage images "$DISK" "$STORAGE"; STORAGE="$PICKED"

CONFIRMED=0
if [ "$INTERACTIVE" = 1 ] && [ "$ASSUME_YES" != 1 ]; then
  choice=$(whiptail --backtitle "fog" --title "Fog on Proxmox" --menu \
    "A new Fog server as a VM on this node:\n\n  VM $VMID, called $VM_HOSTNAME\n  $CORES cores, $RAM MB of memory\n  $DISK GB disk on $STORAGE\n  network $IPV4 on $BRIDGE" 18 70 3 \
    "default"  "Create it with these settings" \
    "advanced" "Choose every setting" \
    "cancel"   "Change nothing" 3>&1 1>&2 2>&3) || die "cancelled."
  case "$choice" in
    cancel) msg "nothing was created."; exit 0 ;;
    default) CONFIRMED=1 ;;
    advanced)
      ask VMID        "VM ID"                                     "$VMID"
      ask VM_HOSTNAME "Hostname (also http://<name>.local)"       "$VM_HOSTNAME"
      ask DISK        "Disk size in GB (apps and backups live here)" "$DISK"
      ask CORES       "CPU cores"                                 "$CORES"
      ask RAM         "Memory in MB"                              "$RAM"
      ask CPU         "CPU type ('host' unless VMs migrate between unlike CPUs)" "$CPU"
      ask_storage images "Storage for the VM's disk" "$STORAGE"; STORAGE="$PICKED"
      ask BRIDGE      "Network bridge"                            "$BRIDGE"
      ask IPV4        "IPv4: 'dhcp' or a static address like 192.168.1.50/24" "$IPV4"
      case "$IPV4" in dhcp) ;; *) ask GATEWAY "Gateway" "$GATEWAY" ;; esac
      ask VLAN        "VLAN tag (blank for none)"                 "$VLAN"
      ask DNS         "DNS server (blank to use DHCP's)"          "$DNS"
      ask FOG_TZ      "Timezone"                                  "$FOG_TZ"
      ask FOG_PORT    "Port for the Fog dashboard"                "$FOG_PORT"
      ask FOG_SOURCE  "Where Fog is hosted (repo URL, directory, or latest.json)" "$FOG_SOURCE"
      if whiptail --backtitle "fog" --title "Root password" --yesno \
        "Set a root password inside the VM?\n\nWithout one, root can't log in on the console; SSH keys (--ssh-keys) still work, and the dashboard needs neither." \
        12 70 --defaultno; then
        VM_PASSWORD=$(whiptail --backtitle "fog" --title "Root password" --passwordbox \
          "Root password for the VM" 10 70 3>&1 1>&2 2>&3) || die "cancelled."
      fi
      if whiptail --backtitle "fog" --title "Admin account" --yesno \
        "Create Fog's admin account now instead of in the browser?\n\nAnswering no leaves setup waiting at http://<ip>:$FOG_PORT." \
        12 70 --defaultno; then
        ask FOG_ADMIN_USER "Fog admin username" "${FOG_ADMIN_USER:-admin}"
        FOG_ADMIN_PASSWORD=$(whiptail --backtitle "fog" --title "Admin account" --passwordbox \
          "Fog admin password (10 characters or more)" 10 70 3>&1 1>&2 2>&3) || die "cancelled."
      fi
      ;;
  esac
fi

# ----------------------------------------------------------- validation ---

# A source typed into the advanced dialog was chosen too.
[ "$FOG_SOURCE" = "$DEFAULT_SOURCE" ] || SOURCE_GIVEN=1

printf '%s' "$VMID" | grep -Eq '^[0-9]{3,}$' || die "VM id must be a number of 100 or more (got '$VMID')."
printf '%s' "$VM_HOSTNAME" | grep -Eq '^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$' || \
  die "hostname '$VM_HOSTNAME' isn't a valid DNS label."
printf '%s' "$DISK"  | grep -Eq '^[0-9]+$' || die "disk size must be a whole number of GB."
printf '%s' "$CORES" | grep -Eq '^[0-9]+$' || die "cores must be a number."
printf '%s' "$RAM"   | grep -Eq '^[0-9]+$' || die "memory must be a number of MB."
printf '%s' "$FOG_PORT" | grep -Eq '^[0-9]{2,5}$' && [ "$FOG_PORT" -le 65535 ] || die "port must be a number from 10 to 65535."
# Everything below reaches pct/qm option strings (comma-separated), a
# cloud-init or unit file, or a URL: each is held to what it can be.
valid_url "$FOG_SOURCE" || die "--source must be an http:// or https:// URL without spaces, quotes, ?, # or @ (got '$FOG_SOURCE')."
for v in "$FOG_MANIFEST_URL" "$FOG_RAW_BASE"; do
  [ -z "$v" ] || valid_url "$v" || die "'$v' isn't a URL fog will use (--manifest-url / --raw-base)."
done
case "$FOG_BRANCH" in
  ''|/*|-*|*..*|*[!A-Za-z0-9._/-]*) die "--branch '$FOG_BRANCH' isn't a branch name fog will use." ;;
esac
printf '%s' "$BRIDGE" | grep -Eq '^[A-Za-z0-9_.-]+$' || die "bridge '$BRIDGE' isn't a bridge name."
[ -z "$VLAN" ] || printf '%s' "$VLAN" | grep -Eq '^[0-9]{1,4}$' || die "VLAN must be a number."
[ -z "$MTU" ]  || printf '%s' "$MTU" | grep -Eq '^[0-9]{3,5}$' || die "MTU must be a number."
[ -z "$GATEWAY" ] || printf '%s' "$GATEWAY" | grep -Eq '^[0-9A-Fa-f:.]+$' || die "gateway '$GATEWAY' isn't an IP address."
[ -z "$DNS" ] || printf '%s' "$DNS" | grep -Eq '^[0-9A-Fa-f:. ]+$' || die "DNS '$DNS' isn't a list of IP addresses."
[ -z "$SEARCHDOMAIN" ] || printf '%s' "$SEARCHDOMAIN" | grep -Eq '^[A-Za-z0-9. -]+$' || die "search domain '$SEARCHDOMAIN' isn't a domain."
[ -z "$FOG_TZ" ] || { printf '%s' "$FOG_TZ" | grep -Eq '^[A-Za-z0-9_+/-]+$' && case "$FOG_TZ" in *..*) false ;; esac; } \
  || die "timezone '$FOG_TZ' isn't a zone name like Europe/London."
[ -z "$MTU" ] || printf '%s' "$MTU" | grep -Eq '^[0-9]+$' || die "MTU must be a number."
[ "$DISK" -ge 8 ]   || die "8 GB is the floor for the disk; Docker images alone outgrow less."
[ "$RAM"  -ge 1024 ] || die "1024 MB is the floor for memory."
[ "$NODE_CORES" -eq 0 ] || [ "$CORES" -le "$NODE_CORES" ] || \
  die "this node has $NODE_CORES cores, and Proxmox won't start a VM with $CORES."
[ "$NODE_RAM" -eq 0 ] || [ "$RAM" -lt "$NODE_RAM" ] || \
  die "this node has $NODE_RAM MB of memory in all; a VM with $RAM MB wouldn't leave it any."
[ "$RAM"  -ge 2048 ] || warn "$RAM MB is tight once apps run; 8192 is comfortable."
[ "$DISK" -ge 16 ]  || warn "$DISK GB fills quickly once images and backups accumulate."

if qm status "$VMID" >/dev/null 2>&1; then die "VM $VMID already exists on this node."; fi
if pct status "$VMID" >/dev/null 2>&1; then die "container $VMID already exists — pick another id."; fi

case "$IPV4" in
  dhcp) [ -z "$GATEWAY" ] || warn "gateway is ignored with DHCP." ;;
  */*)  printf '%s' "$IPV4" | grep -Eq '^[0-9.]+/[0-9]{1,2}$' || die "--ipv4 '$IPV4' isn't an address with a prefix, like 192.168.1.50/24."
        [ -n "$GATEWAY" ] || die "a static IPv4 needs --gateway."
        # No DHCP to hand out a resolver, so a static VM asks the node's.
        [ -n "$DNS" ] || DNS=$(awk '$1=="nameserver" {print $2; exit}' /etc/resolv.conf) ;;
  *)    die "--ipv4 must be 'dhcp' or an address with a prefix, like 192.168.1.50/24." ;;
esac
case "$IPV6" in
  none|auto|dhcp) ;;
  */*) printf '%s' "$IPV6" | grep -Eq '^[0-9A-Fa-f:]+/[0-9]{1,3}$' || die "--ipv6 '$IPV6' isn't an address with a prefix." ;;
  *) die "--ipv6 must be none, auto, dhcp, or an address/prefix." ;;
esac

if [ -n "$FOG_ADMIN_USER" ] || [ -n "$FOG_ADMIN_PASSWORD" ]; then
  [ -n "$FOG_ADMIN_USER" ] && [ -n "$FOG_ADMIN_PASSWORD" ] || \
    die "preseeding the admin account needs both --admin-user and --admin-password."
  # Fog's own rule, checked here so it fails in a second rather than at the
  # end of an otherwise complete install.
  [ "${#FOG_ADMIN_PASSWORD}" -ge 10 ] || die "Fog requires an admin password of 10 characters or more."
fi
if [ -n "$SSH_KEYS" ]; then
  [ -f "$SSH_KEYS" ] || die "ssh key file '$SSH_KEYS' not found."
fi
if ! ip link show "$BRIDGE" >/dev/null 2>&1; then
  die "bridge '$BRIDGE' doesn't exist on this node."
fi

pick_storage images "$DISK" "$STORAGE"; STORAGE="$PICKED"
FREE=$(storage_free "$STORAGE")
[ "${FREE:-0}" -ge "$DISK" ] || warn "$STORAGE has ${FREE:-0} GB free, less than the $DISK GB disk can grow to."
pick_storage iso 1 "$ISO_STORAGE"; ISO_STORAGE="$PICKED"

# ----------------------------------------------- resolve and verify fog ---

# Fetched and verified on the node and carried into the VM in the seed: one
# resolution, one place it can fail, before anything has been created.
WORK=$(mktemp -d)
SEED_VOL=""; SEED_PATH=""
cleanup() {
  # The seed holds the passwords: eject it and delete it whatever happened.
  if [ -n "$SEED_PATH" ] && [ -f "$SEED_PATH" ]; then
    qm set "$VMID" --ide2 none,media=cdrom >/dev/null 2>&1 || true
    rm -f "$SEED_PATH"
  fi
  [ -z "${CONSOLE_PID:-}" ] || kill "$CONSOLE_PID" 2>/dev/null || true
  rm -rf "$WORK"
}

# What to look at when a started VM didn't end in a working fog, added to the
# log: how Proxmox and the node's network see it, and its own logs if its
# guest agent answers. Nothing here can hang for long, or fail the script.
STARTED=0
look() {  # <title> <command…>
  printf '\n--- %s\n' "$1"; shift
  timeout 10 "$@" 2>&1 | tail -n 60 || true
}
report() {
  local mac; mac=$(printf '%s' "${MAC:-none}" | tr 'A-Z' 'a-z')
  printf '\n========== state when the script stopped, %s ==========\n' "$(date)"
  look "Proxmox" pveversion
  look "node load and memory" sh -c 'uptime; free -m'
  look "VM status" qm status "$VMID"
  look "VM config" qm config "$VMID"
  look "storage" pvesm status
  look "its network port on this node" ip -s link show "tap${VMID}i0"
  look "bridge $BRIDGE: is the VM's MAC ($mac) seen on it?" sh -c "bridge fdb show br '$BRIDGE' | grep -i '$mac' || echo no"
  look "addresses this node has seen for it" sh -c "ip neigh | grep -i '$mac' || echo none"
  printf '\n--- guest agent\n'
  if timeout 10 qm guest cmd "$VMID" ping 2>&1; then
    echo "answers"
    local c
    for c in 'cloud-init status --long' 'ip -4 addr; ip route; cat /etc/resolv.conf' \
        'systemctl --failed --no-pager; systemctl list-jobs --no-pager' 'df -h /' \
        'ps -eo etime,args --sort=-etime | grep -E "fog-|apt|dpkg|curl|docker" | grep -v grep' \
        'tail -n 60 /var/log/fog-setup.log' 'tail -n 30 /var/log/cloud-init-output.log' \
        'journalctl -u fogd -n 40 --no-pager'; do
      printf '\n--- in the VM: %s\n' "$c"
      guest bash -c "$c" 2>&1 || true
    done
  fi
}
finish() {
  local rc=$1
  # A second Ctrl+C mustn't leave the seed behind.
  trap '' INT TERM; trap - ERR; set +eE
  if [ "$rc" != 0 ] && [ "$STARTED" = 1 ] && [ -n "$LOG" ]; then
    printf '\n     %slooking at why, for the log…%s\n' "$DIM" "$RST" >&2
    report >> "$LOG" 2>&1
    printf '%s  !%s everything the VM said, and its state now, is in\n       %s\n' "$YLW" "$RST" "$LOG" >&2
  fi
  cleanup
}
trap 'finish $?' EXIT
trap 'note "stopped with Ctrl+C"; exit 130' INT
trap 'note "stopped"; exit 143' TERM

INSTALL_SH="$WORK/install.sh"
ARCH=amd64
# The release is resolved and verified here on the node, by the resolver
# block above — the same code install.sh runs — and nothing fetched is ever
# executed on the node, not even with --dry-run: install.sh is taken from the
# signed manifest and checked against its sha256, and only those verified
# bytes go into the VM (where install.sh verifies everything it fetches
# again). It all fails before anything has been created.
SOURCE=$FOG_SOURCE
BRANCH=$FOG_BRANCH
MANIFEST_URL=$FOG_MANIFEST_URL
RAW_BASE=$FOG_RAW_BASE
RELEASE_KEYS="${FOG_RELEASE_KEYS:-MCowBQYDK2VwAyEAzrGQX7hwCDQn0KNY31d+VHb3CU2wIg/qt7CeHpDzMUg=}"
ALLOW_UNSIGNED="${FOG_ALLOW_UNSIGNED:-0}"
ALLOW_OLD="${FOG_ALLOW_OLD_RELEASE:-0}"
fog_normalize
if [ "$ALLOW_UNSIGNED" = 1 ]; then
  warn "FOG_ALLOW_UNSIGNED=1 — the release manifest's signature is NOT checked."
elif ! find_openssl; then
  die "checking fog's release signature needs openssl with ed25519 on this node: apt-get install openssl."
fi
if ! fog_resolve; then
  while read -r h; do
    [ -z "$h" ] || [ -n "$(node_addr "$h")" ] || unresolvable_hint "$h" >&2
  done < <(candidates | while IFS= read -r c; do url_host "${c%%|*}"; echo; done | sort -u)
  default_source_hint
  die "set --source to where you host Fog, or --manifest-url to its latest.json."
fi
MANIFEST_RESOLVED=$MANIFEST_URL
INSTALL_ART=$(artifact install.sh) || \
  die "the release at $MANIFEST_URL lists no install.sh — it predates this script; use a newer release."
INSTALL_SH_URL=${INSTALL_ART%% *}
fog_get "$INSTALL_ART" "$INSTALL_SH" 1048576
chmod 0600 "$INSTALL_SH"
BIN_ART=$(artifact "linux-$ARCH") || die "the release at $MANIFEST_URL has no linux-$ARCH fogd."
# The binary's URL is absolute and can sit on a different host than
# --source — a source given as an IP still hands out http://gitea.lan/...
# downloads — so each host is checked here, before anything is created, not
# ten minutes into the install.
ARTIFACT_URL=$(fog_reachable "${BIN_ART%% *}")
SOURCE_HOSTS=$(for u in "$INSTALL_SH_URL" "$MANIFEST_RESOLVED" "$ARTIFACT_URL"; do
  [ -z "$u" ] || { url_host "$u"; echo; }
done | sort -u)
PIN_HOSTS=""
for h in $SOURCE_HOSTS; do
  addr=$(node_addr "$h")
  [ -n "$addr" ] || { unresolvable_hint "$h" >&2
    die "the release manifest at $MANIFEST_RESOLVED points downloads at '$h'."; }
  PIN_HOSTS="$PIN_HOSTS $addr $h"
done
curl -fsSL --connect-timeout 10 -r 0-0 -o /dev/null "$ARTIFACT_URL" 2>/dev/null || \
  die "the fogd binary the manifest names isn't downloadable from this node: $ARTIFACT_URL"

# ------------------------------------------------------------- summary ---

NET0="virtio,bridge=$BRIDGE"
[ -z "$VLAN" ] || NET0="$NET0,tag=$VLAN"
[ -z "$MTU" ]  || NET0="$NET0,mtu=$MTU"

IMAGE_NAME=$(basename "$IMAGE_URL")
IMAGE_CACHE=/var/cache/fog-proxmox-vm
IMAGE="$IMAGE_CACHE/$IMAGE_NAME"

create_args=(
  "$VMID"
  --name "$VM_HOSTNAME"
  --ostype l26
  --machine q35
  --cpu "$CPU"
  --cores "$CORES" --memory "$RAM"
  --scsihw virtio-scsi-single
  --scsi0 "$STORAGE:0,import-from=$IMAGE,discard=on,iothread=1,ssd=1"
  --boot order=scsi0
  --net0 "$NET0"
  # Cloud images speak on the serial port; Proxmox's console attaches there.
  --serial0 socket --vga serial0
  --agent enabled=1
  --onboot "$ONBOOT"
  --description "Fog — home server control plane. Dashboard on :$FOG_PORT. Created by proxmox-vm.sh."
)
[ -z "$TAGS" ] || create_args+=(--tags "$TAGS")

printf '\n   %sthis will create%s\n' "$BOLD" "$RST"
printf '     VM          %s  (%s, cpu %s)\n' "$VMID" "$VM_HOSTNAME" "$CPU"
printf '     resources   %s cores · %s MB RAM · %s GB on %s\n' "$CORES" "$RAM" "$DISK" "$STORAGE"
printf '     network     %s on %s%s\n' "$IPV4" "$BRIDGE" "$([ -n "$VLAN" ] && echo " · VLAN $VLAN")"
printf '     image       %s\n' "$IMAGE_URL"
printf '     install.sh  %s\n' "$INSTALL_SH_URL"
printf '     fog         %s · port %s · %s\n' "$FOG_SOURCE" "$FOG_PORT" "$FOG_TZ"
printf '     admin       %s\n\n' \
  "$([ -n "$FOG_ADMIN_USER" ] && echo "$FOG_ADMIN_USER (created during install)" || echo "created in the browser afterwards")"

if [ "$DRY_RUN" = 1 ]; then
  # Printed to be pasted: quote only what a shell would otherwise split.
  printf '   %sqm create%s' "$DIM" "$RST"
  for a in "${create_args[@]}"; do
    case "$a" in *[!A-Za-z0-9=/.:_,-]*) printf " '%s'" "$a" ;; *) printf ' %s' "$a" ;; esac
  done
  printf '\n\n'
  exit 0
fi

if [ "$ASSUME_YES" != 1 ] && [ "$CONFIRMED" != 1 ]; then
  if [ "$INTERACTIVE" = 1 ]; then
    whiptail --backtitle "fog" --title "Create it?" --yesno \
      "Create VM $VMID on $STORAGE and install Fog into it?" 9 70 || { msg "nothing was created."; exit 0; }
  elif [ -t 0 ]; then
    printf '   Continue? [y/N] '; read -r reply
    case "$reply" in y|Y|yes) ;; *) msg "nothing was created."; exit 0 ;; esac
  fi
fi

# ------------------------------------------------------------ the image ---

# Kept between runs and checked against Debian's published sums each time, so
# a second VM skips the download and a new point release replaces the old.
SUMS_URL="${IMAGE_URL%/*}/SHA512SUMS"
WANT_SUM=$({ curl -fsSL --connect-timeout 10 "$SUMS_URL" 2>/dev/null || true; } | awk -v f="$IMAGE_NAME" '$2==f {print $1}') || true
[ -n "$WANT_SUM" ] || die "couldn't read the checksum for $IMAGE_NAME from $SUMS_URL."
install -d -m 0755 "$IMAGE_CACHE"
if [ -f "$IMAGE" ] && [ "$(sha512sum "$IMAGE" | awk '{print $1}')" = "$WANT_SUM" ]; then
  ok "Debian image cached"
else
  msg "downloading $IMAGE_NAME"
  if [ -t 1 ]; then
    curl -fL --connect-timeout 10 --progress-bar "$IMAGE_URL" -o "$IMAGE.part"
  else
    curl -fsSL --connect-timeout 10 "$IMAGE_URL" -o "$IMAGE.part"
  fi
  [ "$(sha512sum "$IMAGE.part" | awk '{print $1}')" = "$WANT_SUM" ] || \
    { rm -f "$IMAGE.part"; die "$IMAGE_NAME doesn't match its published checksum — not using it."; }
  mv "$IMAGE.part" "$IMAGE"
  ok "Debian image verified"
fi

# ------------------------------------------------------------- the VM ---

LOG="/var/log/fog-proxmox-vm-$VMID.log"
(umask 077; rm -f "$LOG"; : > "$LOG") 2>/dev/null || LOG=""
note "proxmox-vm.sh: fog from $FOG_SOURCE, $CORES cores, $RAM MB, ${DISK} GB on $STORAGE, $IPV4 on $BRIDGE${VLAN:+ VLAN $VLAN}"
msg "creating VM $VMID"
qm create "${create_args[@]}" >/dev/null
CREATED=1
qm disk resize "$VMID" scsi0 "${DISK}G" >/dev/null
ok "VM $VMID created"

# The seed's network config matches the NIC by MAC, which only exists now.
MAC=$(qm config "$VMID" | sed -n 's/^net0: virtio=\([0-9A-Fa-f:]*\).*/\1/p')
[ -n "$MAC" ] || die "couldn't read VM $VMID's MAC address from its config."

SEED_DIR="$WORK/seed"; mkdir -p "$SEED_DIR"
seed_env "$WORK/env" "$PIN_HOSTS"
seed_setup_script "$WORK/setup.sh"
seed_meta_data "$SEED_DIR"
seed_network_config "$SEED_DIR" "$MAC"
seed_user_data "$SEED_DIR" "$INSTALL_SH" "$WORK/env" "$WORK/setup.sh"
SEED_VOL="$ISO_STORAGE:iso/fog-seed-$VMID.iso"
SEED_PATH=$(pvesm path "$SEED_VOL")
seed_iso "$SEED_PATH" "$SEED_DIR"
qm set "$VMID" --ide2 "$SEED_VOL,media=cdrom" >/dev/null

# The VM's serial console, read into a file from the moment it starts: what
# Debian and cloud-init say as they come up, and each step of the setup
# script (its tell). It is a socket with room for one listener, so it is let
# go of as soon as the install is over, for qm terminal.
CONSOLE="$WORK/console"; CONSOLE_PID=""
watch_console() {
  : > "$CONSOLE"
  command -v socat >/dev/null 2>&1 || { note "no socat on this node, so the VM's console isn't recorded"; return 0; }
  socat -u "UNIX-CONNECT:/var/run/qemu-server/$VMID.serial0,retry=20,interval=0.5" - 2>/dev/null \
    > >(trap '' INT; perl -e "$CONSOLE_LOGGER" "$CONSOLE" "${LOG:-/dev/null}") &
  CONSOLE_PID=$!
}
# Copies the console to its first file as it comes, and to the log a line at a
# time with the time on it. systemd redraws "a start job is running" several
# times a second: a line that differs only in its numbers is logged again
# after half a minute, not each time.
# shellcheck disable=SC2016  # perl's variables
CONSOLE_LOGGER='
  use strict; use POSIX "strftime"; use IO::Handle;
  open(my $raw, ">>", $ARGV[0]) or die; open(my $log, ">>", $ARGV[1]) or die;
  $_->autoflush(1) for $raw, $log;
  my ($buf, $last, $at) = ("", "", 0);
  while (sysread(STDIN, my $in, 8192)) {
    print $raw $in;
    $buf .= $in;
    while ($buf =~ s/^([^\r\n]*)[\r\n]+//) {
      my $l = $1;
      $l =~ s/\e\[[0-9;?]*[A-Za-z]//g; $l =~ s/[^\x20-\x7e]//g;
      next unless $l =~ /\S/;
      (my $same = $l) =~ s/[\d*\s]+//g;
      next if $same eq $last && time - $at < 30;
      ($last, $at) = ($same, time);
      print $log strftime("%T", localtime), " vm    $l\n";
    }
  }
'
stop_console() {
  [ -z "$CONSOLE_PID" ] || { kill "$CONSOLE_PID" 2>/dev/null || true; wait "$CONSOLE_PID" 2>/dev/null || true; }
  CONSOLE_PID=""
}

# Its lines as plain text: no colours, nothing that could move this
# terminal's cursor, no blank ones.
console_lines() {
  tail -c 65536 "$CONSOLE" 2>/dev/null | tr '\r' '\n' \
    | sed -e $'s/\033\\[[0-9;?]*[A-Za-z]//g' | LC_ALL=C tr -cd '\n\40-\176' \
    | sed -e 's/^ *\[ *[0-9]*\.[0-9]*\] *//' -e 's/^ *//' | grep -v '^$' || true
}
console_line() { console_lines | tail -n 1; }

elapsed() { printf '%d:%02d' $((SECONDS / 60)) $((SECONDS % 60)); }

# One dim line that is written over, on a terminal only; a log gets the
# steps and not the ticking.
status() {
  if [ -t 1 ]; then
    local w; w=$(( $(tput cols 2>/dev/null || echo 80) - 8 ))
    printf '\r\033[K     %s%s%s' "$DIM" "${1:0:$w}" "$RST"
  fi
}
clear_status() { if [ -t 1 ]; then printf '\r\033[K'; fi; }

msg "starting VM $VMID"
[ -z "$LOG" ] || printf '     %slog: %s%s\n' "$DIM" "$LOG" "$RST"
qm start "$VMID" >/dev/null
STARTED=1
watch_console

# ------------------------------------------------- watching the install ---

# Runs a command in the VM through its guest agent; prints its stdout and
# returns its exit code. qm prints JSON, and perl's core JSON::PP reads it.
guest() {
  local out
  out=$(qm guest exec "$VMID" --timeout 60 -- "$@" 2>/dev/null) || return 1
  printf '%s' "$out" | perl -MJSON::PP -0777 -ne '
    my $j = decode_json($_); print $j->{"out-data"} // ""; exit($j->{exitcode} // 1);'
}

msg "booting — Debian first, then cloud-init installs the guest agent"
UP=0; NEXT_PING=0; SECONDS=0
while [ "$SECONDS" -lt 900 ]; do
  LINE=$(console_line)
  if console_lines | grep -q '^fog-setup: failed at '; then
    clear_status
    sleep 2
    printf '%s  the install inside the VM failed — the end of its log:%s\n' "$RED" "$RST" >&2
    console_lines | sed -n 's/^fog-setup: | /     /p' >&2
    die "$(console_lines | sed -n 's/^fog-setup: failed at //p' | tail -n 1)
     The VM is still running: qm terminal $VMID"
  fi
  status "$(elapsed)  ${LINE#fog-setup: }"
  if [ "$SECONDS" -ge "$NEXT_PING" ]; then
    if qm guest cmd "$VMID" ping >/dev/null 2>&1; then UP=1; break; fi
    NEXT_PING=$((SECONDS + 5))
  fi
  sleep 1
done
clear_status
if [ "$UP" != 1 ]; then
  if [ -n "$(console_line)" ]; then
    printf '     the last its console said:\n' >&2
    console_lines | tail -n 12 | sed 's/^/       /' >&2
  fi
  die "VM $VMID's guest agent never answered in 15 minutes.
     Its console shows how far cloud-init got:  qm terminal $VMID"
fi
ok "VM is up"

STATUS=""; LAST_STEP=""; SECONDS=0
while [ "$SECONDS" -lt 1800 ]; do
  STATUS=$(guest cat /var/lib/fog-setup/status 2>/dev/null | tr -d '[:space:]' || true)
  STEP=$(guest cat /var/lib/fog-setup/step 2>/dev/null || true)
  if [ -n "$STEP" ] && [ "$STEP" != "$LAST_STEP" ]; then clear_status; msg "${STEP%$'\n'}"; LAST_STEP="$STEP"; fi
  case "$STATUS" in ok|failed) break ;; esac
  for _ in 1 2 3 4 5; do status "$(elapsed)"; sleep 1; done
done
clear_status
stop_console
case "$STATUS" in
  ok) ;;
  failed)
    printf '%s  the install inside the VM failed — the end of its log:%s\n' "$RED" "$RST" >&2
    guest tail -n 25 /var/log/fog-setup.log >&2 || true
    die "$(guest cat /var/lib/fog-setup/error 2>/dev/null || echo 'see /var/log/fog-setup.log in the VM')" ;;
  *) die "the install inside VM $VMID didn't finish in 30 minutes — see /var/log/fog-setup.log there." ;;
esac
guest cat /var/lib/fog-setup/pinned 2>/dev/null | while read -r line; do
  warn "the VM's DNS didn't know a source host — $line."
  warn "    if that host ever moves, edit the line (or fix the VM's DNS) or updates will stop."
done || true
VERSION=$(guest cat /var/lib/fog-setup/fogd-status 2>/dev/null | perl -MJSON::PP -0777 -ne 'print decode_json($_)->{version} // "?"' || echo "?")
ok "fogd $VERSION answering on :$FOG_PORT"

VM_IP=$(guest ip -4 -o addr show dev eth0 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | head -1 || true)
cleanup; trap - EXIT

# --------------------------------------------------------------- done ---

printf '\n%s   ░░░  fog is up%s\n\n' "$GRN$BOLD" "$RST"
printf '     dashboard   %shttp://%s:%s%s\n' "$BOLD" "${VM_IP:-<vm ip>}" "$FOG_PORT" "$RST"
printf '                 http://%s.local:%s\n' "$VM_HOSTNAME" "$FOG_PORT"
if [ -n "$FOG_ADMIN_USER" ]; then
  printf '     sign in     as %s, with the password you passed in\n' "$FOG_ADMIN_USER"
else
  printf '     first run   open the dashboard to create your admin account\n'
fi
printf '     console     qm terminal %s   (from this node; Ctrl+O to leave)\n' "$VMID"
printf '     VM          %s · %s · %s cores · %s MB · %s GB\n' "$VMID" "$VM_HOSTNAME" "$CORES" "$RAM" "$DISK"
printf '\n     %sSetup asks what you will use Fog for, installs those apps, and%s\n' "$DIM" "$RST"
printf '     %ssays what is left for you to do.%s\n\n' "$DIM" "$RST"
