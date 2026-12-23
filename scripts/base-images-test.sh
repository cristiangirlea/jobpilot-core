#!/bin/sh
# Every Dockerfile's base images are pinned as image:tag@sha256:..., one digest per tag, and
# .github/dependabot.yml lists its directory, so that no pin goes stale. Run from the repository root.
set -eu
bad=0
fail() { echo "FAIL $*" >&2; bad=1; }

files=$(git ls-files -- '*Dockerfile*' ':!*.dockerignore')
[ -n "$files" ] || fail "no Dockerfile found"
# Plain paths only, which mean the same to this shell and in YAML without quotes.
odd=$(printf '%s\n' "$files" | grep -Ev '^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)+$' || true)
[ -z "$odd" ] || { fail "a Dockerfile needs a directory with a plain name: $odd"; exit 1; }
# The bot's docker entry, word for word: compared as text, since reading YAML here would be guesswork.
entry='  - package-ecosystem: docker
    directories:
'
for dir in $(for file in $files; do dirname "$file"; done | sort -u); do
	entry="$entry      - /$dir
"
done
case "$(tr -d '\r' < .github/dependabot.yml)" in
*"
$entry"*) ;;
*) fail ".github/dependabot.yml must contain exactly:
$entry" ;;
esac
pins=
for file in $files; do
	# The images named by FROM, without flags and without the names of earlier stages.
	images=$(tr -d '\r' < "$file" | awk 'toupper($1) == "FROM" {
		i = 2; while ($i ~ /^--/) i++
		if (!($i in stage)) print $i
		if (toupper($(i + 1)) == "AS") stage[$(i + 2)] = 1
	}')
	[ -n "$images" ] || fail "$file: no FROM line found"
	for image in $images; do
		echo "$image" | grep -Eqx '[a-z0-9./_-]+(:[0-9]+/[a-z0-9./_-]+)?:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}' ||
			fail "$file: $image is not image:tag@sha256:digest"
	done
	pins="$pins
$images"
done

twice=$(printf '%s\n' $pins | sort -u | cut -d@ -f1 | uniq -d)
[ -z "$twice" ] || fail "one tag, two digests: $twice"
[ "$bad" -eq 0 ] || exit 1
echo "ok: $(printf '%s\n' $pins | sort -u | grep -c .) base images pinned"
