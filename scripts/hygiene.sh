#!/bin/sh
# Fail if a tracked file, or an untracked one that git doesn't ignore, has an issue
# ID of the maintainer's private tracker, or a home path whose user isn't a
# placeholder (AGENTS.md, "Public repo hygiene").

cd "$(dirname "$0")/.." || exit 1

# Search twice, since --untracked skips tracked files that an ignore rule matches.
search() {
	for untracked in --no-untracked --untracked; do
		# git refuses --untracked if the user's config has submodule.recurse.
		git grep $untracked --no-recurse-submodules --no-color -nI -E "$@" -- . ':(exclude)scripts/hygiene.sh'
		[ $? -le 1 ] || return 1 # 1 is no match, more is an error
	done
}

# Lowercase, as in branches, only at the start of a word, unlike in grammar-2.
ids=$(search 'MAR-[0-9]+|(^|[^A-Za-z0-9])mar-[0-9]+') || exit 1
homes=$(search -o '/(home|Users)/[A-Za-z0-9_]([A-Za-z0-9_.-]*[A-Za-z0-9_])?') || exit 1
homes=$(printf '%s\n' "$homes" | grep -vE ':/(home|Users)/(user|pat|u)$')

[ -n "$ids$homes" ] || exit 0
printf '%s\n' "$ids" "$homes" | sort -u | grep .
echo 'hygiene: this repo is public: use placeholders such as ABC-12, /home/user or <you> instead'
exit 1
