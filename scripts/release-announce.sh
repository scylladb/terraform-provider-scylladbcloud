#!/usr/bin/env bash
# Announces the result of a release in Slack, through the incoming webhook
# of the "Terraform Provider Releases" Slack app. The release workflow runs
# it at the end of its publish job. See RELEASING.md.
#
# Usage: scripts/release-announce.sh success|failure VERSION NOTES_FILE
#
# Environment:
#   SLACK_WEBHOOK  the webhook URL; without it nothing is sent
#   REPO           owner/name on GitHub (default: GITHUB_REPOSITORY)
#   RUN_URL        link to the workflow run
#   STARTED_BY     GitHub login of who started the run
#   APPROVED_BY    GitHub login of who approved the publish job
#   PRINT=1        print the message instead of sending it
#
# Never prints the webhook URL: anyone who has it can post to the channel.
set -euo pipefail

if [ $# -ne 3 ]; then
	echo "usage: $0 success|failure VERSION NOTES_FILE" >&2
	exit 2
fi
status="$1"
version="$2"
notes_file="$3"
repo="${REPO:-${GITHUB_REPOSITORY:-scylladb/terraform-provider-scylladbcloud}}"
release_url="https://github.com/${repo}/releases/tag/${version}"
registry_url="https://registry.terraform.io/providers/scylladb/scylladbcloud/${version#v}"

if [ -z "${SLACK_WEBHOOK:-}" ] && [ -z "${PRINT:-}" ]; then
	echo "::notice::SLACK_RELEASE_WEBHOOK is not set, so the release is not announced in Slack."
	exit 0
fi

# A compact report: the summary paragraph from the top of the notes, if
# any, and the number of entries in each section. The full notes stay on
# the release page.
summary=""
counts=""
if [ "$status" = success ] && [ -f "$notes_file" ]; then
	body="$(sed '/^<details>/,$d' "$notes_file")"
	summary="$(sed '/^### /,$d' <<<"$body" |
		sed -E -e 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g' \
			-e 's/\*\*([^*]+)\*\*/*\1*/g' \
			-e 's/\[([^]]+)\]\(([^)]+)\)/<\2|\1>/g' | cat -s)"
	summary="${summary:0:1500}"
	counts="$(awk '
		/^### / { if (name != "") { printf "%s*%s:* %d", sep, name, n; sep = " · " } name = substr($0, 5); n = 0; next }
		/^[*-] / { n++ }
		END { if (name != "") printf "%s*%s:* %d", sep, name, n }' <<<"$body")"
fi

fields="$(jq -n --arg s "${STARTED_BY:-}" --arg a "${APPROVED_BY:-}" '
	[ (if $s != "" then {type: "mrkdwn", text: "*Started by*\n\($s)"} else empty end),
	  (if $a != "" then {type: "mrkdwn", text: "*Approved by*\n\($a)"} else empty end) ]')"

if [ "$status" = success ]; then
	payload="$(jq -n --arg v "$version" --arg rel "$release_url" --arg reg "$registry_url" \
		--arg summary "$summary" --arg counts "$counts" --arg run "${RUN_URL:-}" --argjson who "$fields" '{
		text: "Terraform provider \($v) released",
		blocks: ([
			{type: "header", text: {type: "plain_text", text: "🚀 Terraform provider \($v) released"}},
			{type: "section", fields: ([
				{type: "mrkdwn", text: "*Release*\n<\($rel)|\($v)>"},
				{type: "mrkdwn", text: "*Terraform Registry*\n<\($reg)|scylladb/scylladbcloud \($v | ltrimstr("v"))>"}
			] + $who)}]
			+ (if $summary | test("\\S") then [{type: "section", text: {type: "mrkdwn", text: $summary}}] else [] end)
			+ [{type: "section", text: {type: "mrkdwn", text:
				((if $counts != "" then $counts + "\n" else "" end) + "<\($rel)|Full release notes>")}}]
			+ (if $run != "" then [{type: "context", elements: [{type: "mrkdwn", text: "<\($run)|Release run>"}]}] else [] end))
	}')"
else
	payload="$(jq -n --arg v "$version" --arg run "${RUN_URL:-}" --argjson who "$fields" '{
		text: "Terraform provider \($v): publishing failed",
		blocks: ([
			{type: "header", text: {type: "plain_text", text: "⚠️ Terraform provider \($v): publishing failed"}},
			{type: "section", text: {type: "mrkdwn", text: "The publish job failed after approval. Check the run and the Releases page before trying again: a version that was published cannot be released again."}}]
			+ (if ($who | length) > 0 then [{type: "section", fields: $who}] else [] end)
			+ (if $run != "" then [{type: "context", elements: [{type: "mrkdwn", text: "<\($run)|Release run>"}]}] else [] end))
	}')"
fi

if [ -n "${PRINT:-}" ]; then
	echo "$payload"
	exit 0
fi
if ! curl -sS --fail-with-body -o /dev/null -X POST -H 'Content-Type: application/json; charset=utf-8' \
	--data "$payload" "$SLACK_WEBHOOK"; then
	echo "::warning::The Slack announcement failed. The release itself is not affected."
fi
