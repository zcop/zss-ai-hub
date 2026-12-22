#!/usr/bin/env bash
# Build one distribution. The desktop locates its CLI
# beside itself, so keep the two executables together in every archive.
set -euo pipefail
# Both Gio targets require CGO. Release builds must fail if the platform
# development libraries are missing instead of substituting a browser.
if [[ $GOOS == linux || $GOOS == darwin ]]; then
    export CGO_ENABLED=1
else
    export CGO_ENABLED=0
fi

if [[ ${GITHUB_REF_TYPE:-} == tag ]]; then
    tag=$GITHUB_REF_NAME
    if [[ ! $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]]; then
        echo 'Expected a version tag such as v1.2.3 or v1.2.3-rc.1' >&2
        exit 1
    fi
else
    tag="v0.0.0-dev.$(git rev-parse --short=12 HEAD)"
fi

name="zai-$tag-$GOOS-$GOARCH"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
package="$work/$name"
mkdir -p "$package" dist
suffix=
desktop_flags='-s -w'
if [[ $GOOS == windows ]]; then
    suffix=.exe
    desktop_flags+=' -H=windowsgui'
fi

go vet -mod=readonly ./...
go build -mod=readonly -trimpath -ldflags "-s -w -X zss.local/zai/internal/diagnostics.Version=${tag#v}" \
    -o "$package/zai$suffix" ./cmd/zai
go build -mod=readonly -trimpath -ldflags "$desktop_flags" \
    -o "$package/zai-desktop$suffix" ./cmd/zai-desktop
if [[ $GOOS == linux && $(go env GOHOSTOS) == linux && $GOARCH == "$(go env GOHOSTARCH)" ]]; then
    test "$("$package/zai" --version)" = "${tag#v}"
    "$package/zai" --help >/dev/null
fi

cp LICENSE "$package/"
# Include license and notice files for the Go runtime and every module
# linked on this platform, including nested third-party licenses.
go list -mod=readonly -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}}:{{.Dir}}{{end}}{{end}}' \
    ./cmd/zai ./cmd/zai-desktop | LC_ALL=C sort -u > "$work/modules"
{
    printf 'Go runtime\n\n'
    cat "$(go env GOROOT)/LICENSE"
    while IFS=: read -r module dir; do
        find "$dir" -type f \( -iname 'LICENSE*' -o -iname 'NOTICE*' \) -print0 |
            LC_ALL=C sort -z > "$work/notices"
        if [[ ! -s $work/notices ]]; then
            echo "Missing license for $module" >&2
            exit 1
        fi
        while IFS= read -r -d '' file; do
            printf '\n\n%s / %s\n\n' "$module" "${file#"$dir"/}"
            cat "$file"
        done < "$work/notices"
    done < "$work/modules"
} > "$package/THIRD_PARTY_NOTICES.txt"

if [[ $GOOS == windows ]]; then
    (cd "$work" && zip -qr "$name.zip" "$name" && unzip -tq "$name.zip")
    mv "$work/$name.zip" dist/
else
    tar -C "$work" -czf "dist/$name.tar.gz" "$name"
    tar -tzf "dist/$name.tar.gz"
fi
