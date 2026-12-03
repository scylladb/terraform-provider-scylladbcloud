#!/usr/bin/env bash
# Checks changelog entries against the rules in the Changelog section of
# CONTRIBUTING.md. The PR checks workflow runs it on the entry of the PR.
#
# Usage: scripts/changelog-check.sh FILE...
#
# Needs docs/ next to this script to check the resource names.
set -euo pipefail

if [ $# -eq 0 ]; then
	echo "usage: $0 FILE..." >&2
	exit 2
fi

docs="$(cd "$(dirname "$0")/.." && pwd)/docs"
max=100
bad=0

error() { # FILE LINE MESSAGE
	if [ "${GITHUB_ACTIONS:-}" = true ]; then
		echo "::error file=$1,line=$2::$3"
	else
		echo "$1:$2: $3" >&2
	fi
	bad=1
}

check_text() { # FILE LINE TYPE TEXT
	local file=$1 line=$2 type=$3 text=$4
	local prefix kind name body plain first allowed example

	case $type in
	new-resource | new-data-source)
		kind=${type#new-}s
		if [[ ! $text =~ ^scylladbcloud_([a-z0-9_]+)$ ]]; then
			error "$file" "$line" "A $type entry has only the name, for example: scylladbcloud_cluster"
		elif [ ! -f "$docs/$kind/${BASH_REMATCH[1]}.md" ]; then
			error "$file" "$line" "docs/$kind/${BASH_REMATCH[1]}.md does not exist. Check the name, then run make generate."
		fi
		return
		;;
	esac

	if [[ ! $text =~ ^(provider|(resource|data-source)/scylladbcloud_([a-z0-9_]+)):\ (.*)$ ]]; then
		error "$file" "$line" "Start with provider:, resource/scylladbcloud_<name>: or data-source/scylladbcloud_<name>:, for example: resource/scylladbcloud_cluster: Fix …"
		return
	fi
	prefix=${BASH_REMATCH[1]} kind=${BASH_REMATCH[2]} name=${BASH_REMATCH[3]} body=${BASH_REMATCH[4]}

	if [ -n "$kind" ] && [ ! -f "$docs/${kind}s/$name.md" ]; then
		error "$file" "$line" "docs/${kind}s/$name.md does not exist. Use the name of a $kind."
	fi
	if [ ${#body} -gt $max ]; then
		error "$file" "$line" "The text after \"$prefix: \" has ${#body} characters. The limit is $max. Put the details in the PR description or the docs."
	fi

	plain=$body
	while [[ $plain =~ ^(.*)\`[^\`]*\`(.*)$ ]]; do
		plain=${BASH_REMATCH[1]}${BASH_REMATCH[2]}
	done
	if [[ $plain == *". "* || $plain == *"; "* ]]; then
		error "$file" "$line" "Write one sentence. Put each change in its own block, and the details in the PR description or the docs."
	fi
	if [[ $body == *. ]]; then
		error "$file" "$line" "Remove the period at the end."
	fi

	first=${body%% *}
	case $type in
	bug) allowed="Fix" example="Fix a replace after import" ;;
	feature) allowed="Add" example="Add import of a cluster by name" ;;
	enhancement) allowed="Add Show Support Validate" example="Validate \`min_nodes\` at plan" ;;
	*) allowed="" ;;
	esac
	if [ -n "$allowed" ] && [[ " $allowed " != *" $first "* ]]; then
		error "$file" "$line" "Start the text of a \"$type\" entry with ${allowed// / or }, for example: $prefix: $example"
	elif [[ ! $first =~ ^[A-Z] ]]; then
		error "$file" "$line" "Start the text after \"$prefix: \" with a capital letter."
	fi
}

check_file() { # FILE
	local file=$1 n=0 open=0 blocks=0 start=0 lines=0 type="" text="" textline=0 l
	while IFS= read -r l || [ -n "$l" ]; do
		n=$((n + 1))
		l=${l%$'\r'}
		if [[ $l == '```release-note:'* ]]; then
			[ $open = 1 ] && error "$file" "$n" "A block starts before the previous block ends."
			type=${l#'```release-note:'}
			case $type in
			breaking-change | new-resource | new-data-source | feature | enhancement | bug | note) ;;
			*) error "$file" "$n" "Unknown block type \"$type\"." ;;
			esac
			open=1 blocks=$((blocks + 1)) start=$n lines=0
		elif [ "$l" = '```' ]; then
			if [ $open = 0 ]; then
				error "$file" "$n" "A block ends without a start."
			elif [ $lines = 0 ]; then
				error "$file" "$start" "The block is empty."
			elif [ $lines -gt 1 ]; then
				error "$file" "$start" "Write the entry on one line. Put each change in its own block."
			else
				check_text "$file" "$textline" "$type" "$text"
			fi
			open=0
		elif [ $open = 1 ] && [[ $l =~ [^[:space:]] ]]; then
			lines=$((lines + 1)) text=$l textline=$n
		fi
	done <"$file"
	[ $open = 1 ] && error "$file" "$start" "The block is not closed."
	[ $blocks = 0 ] && error "$file" 1 "The file has no release-note block."
	return 0
}

for f in "$@"; do
	check_file "$f"
done
exit $bad
