#!/bin/sh
# Usage: release.sh v0.1.0
#
# Makes the release commit and its three tags on top of HEAD, and tries them as a user
# would, in an empty project. It pushes nothing. Needs SQLOPT_DSN.
set -eu
version=$1
: "${SQLOPT_DSN:?is not set}"
repo=github.com/ken-tunc/sqlopt
root=$(git rev-parse --show-toplevel)
cd "$root"
test -z "$(git status --porcelain)" || { echo "uncommitted changes"; exit 1; }
echo "$version" | grep -Eq '^v0\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || { echo "not a version: $version"; exit 1; }
for tag in "$version" "postgres/$version" "sqlite/$version"; do
	if git rev-parse -q --verify "refs/tags/$tag" >/dev/null; then echo "$tag exists"; exit 1; fi
done

# Let go read this clone instead of GitHub, without the public proxy, the checksum
# database and the module cache. They remember a version forever.
tmp=$(mktemp -d)
trap 'chmod -R u+w "$tmp"; rm -rf "$tmp"' EXIT
export GOPRIVATE=$repo GOWORK=off GOFLAGS=-modcacherw GOMODCACHE="$tmp/mod" GOBIN="$tmp/bin"
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="url.file://$root.insteadOf" GIT_CONFIG_VALUE_0="https://$repo"

# The zip of the core has no files of the other modules, so its checksum stays right
# when go.mod and go.sum of the other modules change.
git checkout -q --detach
git tag "$version"
for m in postgres sqlite; do
	(cd $m && go mod edit -dropreplace "$repo" -require "$repo@$version" && go mod tidy)
done
git -c user.name="github-actions[bot]" -c user.email="41898282+github-actions[bot]@users.noreply.github.com" commit -qam "Release $version"
git tag -f "$version" >/dev/null
git tag "postgres/$version"
git tag "sqlite/$version"

for db in postgres sqlite; do
	mkdir -p "$tmp/$db/db"
	cp -r examples/$db/db/schema.sql examples/$db/db/queries "$tmp/$db/db/"
	sed "s|$repo/examples/$db|example.com/app|" examples/$db/sqlopt.json > "$tmp/$db/sqlopt.json"
	(
		cd "$tmp/$db"
		go mod init example.com/app
		go get -tool "$repo/$db/cmd/sqlopt-$db@$version"
		go tool "sqlopt-$db" version | grep -F "sqlopt-$db $version "
		go tool "sqlopt-$db" gen
		go mod tidy
		go tool "sqlopt-$db" check
		go vet ./...
	)
done
echo "ok: $version"
