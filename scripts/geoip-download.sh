#!/usr/bin/env bash
#
# Download (or update) the GeoIP database the server resolves click countries and cities with
# (docs/ANALYTICS.md, "Cities"; docs/SETUP.md, "GeoIP database"). Nothing is called per click: the server
# reads this local file and picks up a new version by itself (GEOIP_RELOAD, default every 5 minutes).
#
# Usage:
#   scripts/geoip-download.sh [--source maxmind|dbip] [--edition city|country] [--dir DIR]
#
#   --source   maxmind: MaxMind GeoLite2, needs your own free licence key in MAXMIND_LICENSE_KEY
#                       (optionally MAXMIND_ACCOUNT_ID for the newer account-id permalinks).
#              dbip:    DB-IP IP-to-City/Country Lite, no key (CC BY 4.0).
#              Default: maxmind when MAXMIND_LICENSE_KEY is set, else dbip.
#   --edition  city (default) or country. City answers both the country and the city (~60 MB MaxMind,
#              ~120 MB DB-IP); country is smaller and gives no cities.
#   --dir      where to put the file (default: the current directory). The server looks for
#              GeoLite2-City.mmdb, dbip-city-lite.mmdb, GeoLite2-Country.mmdb, dbip-country-lite.mmdb in its
#              working directory and ./geoip (or GEOIP_DIR), or uses GEOIP_DB.
#
# Safe to re-run (e.g. from cron, twice a week): the download is skipped when the published version is the
# one already installed; the archive is verified (MaxMind: its SHA-256; DB-IP: gzip integrity) and the
# database checked for the MMDB marker before it atomically replaces the old file, so a failed or partial
# download never leaves a broken database behind.
#
# Licences (read them before you distribute anything):
#   * MaxMind GeoLite2: free under the GeoLite EULA, NOT redistributable without MaxMind's consent; you must
#     use a release within 30 days of a newer one (so update regularly), and show the attribution
#     "This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com".
#   * DB-IP Lite: CC BY 4.0, redistributable with the attribution "IP Geolocation by DB-IP" linking to
#     https://db-ip.com. Updated monthly.
#   The Analytics page shows the attribution of the database in use.

set -euo pipefail

source=""
edition="city"
dir="."

die() { echo "geoip-download: $*" >&2; exit 1; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --source|--edition|--dir) [[ $# -ge 2 ]] || die "$1 needs a value (see --help)" ;;
  esac
  case "$1" in
    --source) source="${2:-}"; shift 2 ;;
    --edition) edition="${2:-}"; shift 2 ;;
    --dir) dir="${2:-}"; shift 2 ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d; s/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown argument $1 (see --help)" ;;
  esac
done

if [[ -z "$source" ]]; then
  if [[ -n "${MAXMIND_LICENSE_KEY:-}" ]]; then source=maxmind; else source=dbip; fi
fi
case "$edition" in city|country) ;; *) die "--edition must be city or country" ;; esac
case "$source" in maxmind|dbip) ;; *) die "--source must be maxmind or dbip" ;; esac
for tool in curl gzip tar sha256sum; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done

mkdir -p "$dir"
# the temporary directory is inside the target directory, so the final mv is an atomic rename
tmp=$(mktemp -d "$dir/.geoip-download.XXXXXX")
trap 'rm -rf "$tmp"' EXIT

# fetch URL OUT [AUTH]: credentials and URLs travel in a curl config on stdin, never on the command line
# (where other users could read them in the process list) and never in the output.
fetch() {
  local url="$1" out="$2" auth="${3:-}"
  {
    printf 'url = "%s"\n' "$url"
    printf 'output = "%s"\n' "$out"
    if [[ -n "$auth" ]]; then printf 'user = "%s"\n' "$auth"; fi
  } | curl --fail --silent --show-error --location --retry 3 --retry-delay 5 --connect-timeout 20 --max-time 900 --config -
}

# check_mmdb FILE: an MMDB database ends with the metadata marker "\xab\xcd\xefMaxMind.com" (in DB-IP's files too)
check_mmdb() {
  local f="$1"
  [[ -s "$f" ]] || die "the downloaded database is empty"
  LC_ALL=C grep -qa $'\xab\xcd\xefMaxMind.com' "$f" || die "the downloaded file is not an MMDB database"
}

# install FILE NAME: atomically replace DIR/NAME with FILE (unless identical)
install_db() {
  local f="$1" name="$2"
  check_mmdb "$f"
  if [[ -f "$dir/$name" ]] && cmp -s "$f" "$dir/$name"; then
    echo "geoip-download: $dir/$name is up to date"
    return
  fi
  chmod 0644 "$f"
  mv -f "$f" "$dir/$name"
  echo "geoip-download: installed $dir/$name ($(du -h "$dir/$name" | cut -f1))"
}

if [[ "$source" == maxmind ]]; then
  [[ -n "${MAXMIND_LICENSE_KEY:-}" ]] || die "MAXMIND_LICENSE_KEY is required for --source maxmind (a free key: https://www.maxmind.com/en/geolite2/signup)"
  ed="GeoLite2-City"
  [[ "$edition" == country ]] && ed="GeoLite2-Country"
  name="$ed.mmdb"
  stamp="$dir/.$ed.tar.gz.sha256" # the checksum of the installed release
  if [[ -n "${MAXMIND_ACCOUNT_ID:-}" ]]; then
    base="https://download.maxmind.com/geoip/databases/$ed/download?suffix="
    auth="$MAXMIND_ACCOUNT_ID:$MAXMIND_LICENSE_KEY"
  else
    base="https://download.maxmind.com/app/geoip_download?edition_id=$ed&license_key=$MAXMIND_LICENSE_KEY&suffix="
    auth=""
  fi
  fetch "${base}tar.gz.sha256" "$tmp/archive.sha256" "$auth" || die "could not download the $ed checksum (check the licence key)"
  sum=$(awk '{print $1}' "$tmp/archive.sha256")
  [[ "$sum" =~ ^[0-9a-f]{64}$ ]] || die "unexpected checksum file from MaxMind"
  if [[ -f "$dir/$name" && -f "$stamp" && "$(cat "$stamp")" == "$sum" ]]; then
    echo "geoip-download: $dir/$name is up to date ($ed)"
    exit 0
  fi
  fetch "${base}tar.gz" "$tmp/archive.tar.gz" "$auth" || die "could not download $ed"
  echo "$sum  $tmp/archive.tar.gz" | sha256sum --check --status || die "$ed: checksum mismatch, nothing installed"
  tar -xzf "$tmp/archive.tar.gz" -C "$tmp" --wildcards "*/$name" || die "$ed: $name not found in the archive"
  found=$(find "$tmp" -name "$name" -type f | head -1)
  [[ -n "$found" ]] || die "$ed: $name not found in the archive"
  install_db "$found" "$name"
  echo "$sum" > "$stamp"
  echo "geoip-download: MaxMind GeoLite2 is not redistributable; update at least every 30 days (GeoLite EULA)."
else
  ed="dbip-city-lite"
  [[ "$edition" == country ]] && ed="dbip-country-lite"
  name="$ed.mmdb"
  stamp="$dir/.$ed.month" # the month of the installed release
  # this month's release, or last month's early in a month before the new one is published
  months=("$(date -u +%Y-%m)" "$(date -u -d "$(date -u +%Y-%m-01) -1 day" +%Y-%m 2>/dev/null || date -u -v-1m +%Y-%m)")
  for m in "${months[@]}"; do
    if [[ -f "$dir/$name" && -f "$stamp" && "$(cat "$stamp")" == "$m" ]]; then
      echo "geoip-download: $dir/$name is up to date ($ed $m)"
      exit 0
    fi
    if fetch "https://download.db-ip.com/free/$ed-$m.mmdb.gz" "$tmp/db.mmdb.gz"; then
      gzip -t "$tmp/db.mmdb.gz" || die "$ed-$m: corrupt archive, nothing installed"
      gzip -dc "$tmp/db.mmdb.gz" > "$tmp/$name"
      install_db "$tmp/$name" "$name"
      echo "$m" > "$stamp"
      echo "geoip-download: DB-IP Lite is CC BY 4.0: show \"IP Geolocation by DB-IP\" (https://db-ip.com) where its data is used."
      exit 0
    fi
  done
  die "could not download $ed (tried ${months[*]})"
fi
