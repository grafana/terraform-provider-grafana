#!/usr/bin/env bash
# Label pull requests with the resources (r/<name>) and data sources
# (ds/<name>) they touch. Changed files are mapped to resources with
# tools/codeowners. Labels are only added, never removed, and a PR gets at
# most MAX_LABELS (default 5) resource labels.
#
# Usage: scripts/label-pr-resources.sh [--dry-run] [PR_NUMBER...]
#
# Without PR numbers, all open non-draft PRs are processed. Uses the current
# gh authentication; the repository is taken from GH_REPO or the current
# checkout.
set -euo pipefail
export LC_ALL=C # consistent ordering for sort/comm

max_labels="${MAX_LABELS:-5}"
dry_run=false
failed=false
prs=()
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=true ;;
    -h|--help) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) prs+=("$arg") ;;
  esac
done

root="$(cd "$(dirname "$0")/.." && pwd)"
repo="${GH_REPO:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
(cd "$root" && go build -o "$tmp/codeowners" ./tools/codeowners)

if [ ${#prs[@]} -eq 0 ]; then
  mapfile -t prs < <(gh pr list --repo "$repo" --state open --limit 1000 --json number,isDraft --jq '.[] | select(.isDraft | not) | .number')
fi

if [ ${#prs[@]} -eq 0 ]; then
  echo "No pull requests to process"
  exit 0
fi

known_labels=$(gh label list --repo "$repo" --limit 2000 --json name --jq '.[].name | select(startswith("r/") or startswith("ds/"))' | sort -u)

for pr in "${prs[@]}"; do
  desired=$(gh api --method GET --paginate "repos/${repo}/pulls/${pr}/files" --jq '.[].filename' \
    | "$tmp/codeowners" --root "$root" --labels \
    | sort -u | comm -12 - <(echo "$known_labels"))
  current=$(gh api --method GET --paginate "repos/${repo}/issues/${pr}/labels" \
    --jq '.[].name | select(startswith("r/") or startswith("ds/"))' | sort -u)

  # Cap the resource labels per PR; broad PRs (e.g. regenerated docs) would
  # otherwise hit GitHub's 100 labels limit.
  have=$(echo "$current" | sed '/^$/d' | wc -l)
  room=$(( max_labels > have ? max_labels - have : 0 ))
  mapfile -t add < <(comm -23 <(echo "$desired") <(echo "$current") | sed '/^$/d' | head -n "$room")

  if [ ${#add[@]} -eq 0 ]; then
    echo "#${pr}: up to date"
    continue
  fi

  echo "#${pr}: add [${add[*]}]"
  if [ "$dry_run" = true ]; then
    continue
  fi

  # Use the REST API rather than `gh pr edit`, which requires extra token
  # scopes (e.g. projects) that GITHUB_TOKEN may not have.
  if ! printf '%s\n' "${add[@]}" | jq -R . | jq -s '{labels: .}' \
    | gh api --method POST "repos/${repo}/issues/${pr}/labels" --input - --silent; then
    echo "#${pr}: failed to add labels" >&2
    failed=true
  fi
done

[ "$failed" = false ]
