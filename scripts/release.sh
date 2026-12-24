#!/bin/bash
# Cut a release: set the version in version.go, add a CHANGELOG.md section listing the
# commits since the last tag, build, commit, and tag vX.Y.Z. With --push, also
# push and publish a GitHub release with the binaries and Arch packages.
#
# Usage: scripts/release.sh <patch|minor|major|X.Y.Z> [--push] [--dry-run]
set -euo pipefail

cd "$(dirname "$0")/.."

usage() { echo "Usage: scripts/release.sh <patch|minor|major|X.Y.Z> [--push] [--dry-run]" >&2; exit 1; }
fail() { echo "release: $1" >&2; exit 1; }

bump="" push=0 dry=0
for arg in "$@"; do
  case "$arg" in
    --push) push=1 ;;
    --dry-run) dry=1 ;;
    -*) usage ;;
    *) [[ -z $bump ]] || usage; bump=$arg ;;
  esac
done
[[ -n $bump ]] || usage

source=internal/maison/version.go
version() { sed -n -E 's/^const Version = "(.*)"$/\1/p' "$source"; }
current=$(version)
[[ $current =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || fail "version '$current' is not X.Y.Z"
major=${BASH_REMATCH[1]} minor=${BASH_REMATCH[2]} patch=${BASH_REMATCH[3]}

case "$bump" in
  patch) next="$major.$minor.$((patch + 1))" ;;
  minor) next="$major.$((minor + 1)).0" ;;
  major) next="$((major + 1)).0.0" ;;
  *)
    [[ $bump =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || usage
    next=$bump
    ;;
esac

tag="v$next"
if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then fail "tag $tag already exists"; fi

if (( ! dry )); then
  [[ -z $(git status --porcelain) ]] || fail "commit or stash your changes first"
  branch=$(git branch --show-current)
  [[ $branch == main ]] || fail "on '$branch'; releases are cut from main"
  if (( push )); then
    gh auth status --hostname github.com >/dev/null 2>&1 || fail "sign in to GitHub first: gh auth login"
    git fetch -q origin main
    git merge-base --is-ancestor origin/main HEAD || fail "main is behind origin; pull first"
  fi
fi

last=$(git describe --tags --abbrev=0 2>/dev/null || true)
notes=$(git log --no-merges --pretty='- %s' "${last:+$last..}HEAD" | grep -v -E '^- Release v[0-9]' || true)
[[ -n $notes ]] || notes="- Maintenance release"

echo "Releasing $current -> $next ($tag)"
echo "$notes"
if (( dry )); then echo "(dry run: nothing changed)"; exit 0; fi

# Until the commit is made, a failure puts these files back.
restore() { git reset -q; git checkout -q -- .; [[ -n $had_changelog ]] || rm -f CHANGELOG.md; rm -f CHANGELOG.md.new; }
had_changelog=$(git ls-files CHANGELOG.md)
trap restore ERR

sed -i -E "s/^const Version = \".*\"$/const Version = \"$next\"/" "$source"
[[ $(version) == "$next" ]]

{
  echo "# Changelog"
  echo
  echo "## $tag — $(date +%Y-%m-%d)"
  echo
  echo "$notes"
  if [[ -f CHANGELOG.md ]]; then
    echo
    tail -n +2 CHANGELOG.md | sed '1{/^$/d}'
  fi
} > CHANGELOG.md.new
mv CHANGELOG.md.new CHANGELOG.md

scripts/build.sh

git add "$source" CHANGELOG.md
git commit -q -m "Release $tag"
trap - ERR
git tag -a "$tag" -m "Release $tag"
echo "Committed and tagged $tag"

if (( push )); then
  git push --atomic origin main "$tag"
  gh release create "$tag" dist/* --verify-tag --title "$tag" --notes "$notes"
else
  echo "Publish with:"
  echo "  git push --atomic origin main $tag"
  echo "  gh release create $tag dist/* --verify-tag --title $tag --generate-notes"
fi
