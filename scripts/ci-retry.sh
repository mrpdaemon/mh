#!/bin/sh
# Re-run what never got a runner in a failed CI run, for .github/workflows/ci-retry.yml.
# Usage: GITHUB_REPOSITORY=<owner>/<repo> RUN_ID=<id> RUN_ATTEMPT=<n> ci-retry.sh [--dry-run]

set -eu

max_attempts=3
api=repos/${GITHUB_REPOSITORY:?}/actions
attempt_url=$api/runs/${RUN_ID:?}/attempts/${RUN_ATTEMPT:?}

dry_run=
case "$#:${1-}" in
0:) ;;
1:--dry-run) dry_run=1 ;;
*)
	echo "usage: ci-retry.sh [--dry-run]" >&2
	exit 2
	;;
esac

no_retry() {
	echo "no retry: $1"
	exit 0
}

run=$(gh api "$attempt_url")
field() { printf '%s\n' "$run" | jq -r "$1"; }

echo "run $RUN_ID, attempt $RUN_ATTEMPT: $(field .conclusion)"
[ "$(field .conclusion)" = failure ] || no_retry "the run didn't fail"
[ "$RUN_ATTEMPT" -lt "$max_attempts" ] || no_retry "this was attempt $RUN_ATTEMPT of at most $max_attempts"

# A job that needs one without a runner is skipped, and re-runs with it.
jobs=$(gh api "$attempt_url/jobs?per_page=100" --jq '.jobs[] | select(.conclusion != "success" and .conclusion != "skipped") | {
	id, name, conclusion,
	never_ran: (.conclusion == "cancelled" and (.runner_id // 0) == 0 and (.steps | length) == 0)
}')
printf '%s\n' "$jobs"
case $jobs in
'') no_retry "no job to re-run" ;;
*'"never_ran":false'*) no_retry "a job failed or was cancelled after it got a runner" ;;
esac

# A branch's name is the pull request author's choice, so it only goes into a quoted
# parameter. Branches of the same name in different forks aren't the same branch.
newer=$(gh api -X GET "$api/workflows/$(field .workflow_id)/runs" \
	-f branch="$(field .head_branch)" -f event="$(field .event)" \
	--jq ".workflow_runs[] | select(.run_number > $(field .run_number)
		and .head_repository.id == $(field .head_repository.id)) | .id")
[ -z "$newer" ] || no_retry "the branch has a newer run"

# The run itself doesn't name its pull request if that's closed or comes from a fork.
if [ "$(field .event)" = pull_request ]; then
	owner=$(field '.head_repository.owner.login // empty')
	[ -n "$owner" ] || no_retry "can't tell if the pull request is open: its repository is gone"
	open=$(gh api -X GET "repos/$GITHUB_REPOSITORY/pulls" \
		-f state=open -f head="$owner:$(field .head_branch)" \
		--jq ".[] | select(.head.repo.id == $(field .head_repository.id)) | .number") || {
		echo "no retry: can't tell if the pull request is open: the lookup failed"
		exit 1
	}
	[ -n "$open" ] || no_retry "the pull request is no longer open"
fi

# Re-running a job starts a new attempt, and GitHub then refuses the old attempt's
# other jobs. So if there are several, re-run everything.
if [ "$(printf '%s\n' "$jobs" | wc -l)" -eq 1 ]; then
	target=$api/jobs/$(printf '%s\n' "$jobs" | jq .id)/rerun
else
	target=$api/runs/$RUN_ID/rerun
fi

echo "retry: POST $target"
[ -n "$dry_run" ] || gh api -X POST "$target"
