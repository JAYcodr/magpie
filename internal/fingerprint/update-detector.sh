#!/bin/sh
set -eu
root=${1:?usage: update-detector.sh /absolute/data-root}
case "$root" in /*) ;; *) exit 2;; esac
umask 077
rev=99c77bca4a9e07c9d17b9f3e44fd0c274e3356b7
mkdir -p "$root"
dir=$(mktemp -d "$root/bank.XXXXXXXX")
get() {
 curl --fail --location --proto '=https' --proto-redir '=https' --retry 3 "https://raw.githubusercontent.com/Ikaleio/dubias/$rev/$1" -o "$dir/${1##*/}"
 printf '%s  %s\n' "$2" "$dir/${1##*/}" | shasum -a 256 -c -
}
get data/unified_bank.json 866ae73584299f1a443399d70ca410a9c3590057a14ee642aa1625f0ae15ed89
get data/shared_detector.bin a209ffa4f8b88620c884bbb3ae4494308b2a81d95996672f034413cb759ebf0f
get holdout/samples.jsonl 8f7a45d9eec4506657eec62729df32055f7926268ed589804d55e7cd46aaa9a3
printf '%s\n' "$dir" > "$dir/active"
mv -f "$dir/active" "$root/active"
