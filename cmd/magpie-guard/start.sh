#!/bin/sh
set -eu
umask 077
base=$(CDPATH='' cd "$(dirname "$0")" && pwd -P)
data="$base/bank/pinned"
if [ -f "$base/bank/active" ]; then data=$(cat "$base/bank/active"); fi
case "${1:---demo}" in
 --demo) home=$(mktemp -d "$base/demo.XXXXXXXX"); set -- -demo; off=1 ;;
 --profile) home="$base/test-profile"; set --; off=0 ;;
 --import) home="$base/test-profile"; set -- -import-model "${2:?Specify requested model}"; off=0 ;;
 *) echo "Use --demo, --profile or --import MODEL"; exit 2 ;;
esac
mkdir -p "$home/.config" "$home/.codex" "$home/tmp"
touch "$home/.guard-only"
exec env -i PATH=/usr/bin:/bin:/usr/sbin:/sbin HOME="$home" TMPDIR="$home/tmp" XDG_CONFIG_HOME="$home/.config" CODEX_HOME="$home/.codex" MAGPIE_NO_ACCOUNTS="$off" MAGPIE_NO_KEYCHAIN=1 "$base/magpie-guard" "$@" -data "$data"
