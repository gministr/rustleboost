#!/bin/bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
source_dir="$root/daemon/third_party/olcrtc"
revision=ae7455145c62294094c551569fae4165823b6ed2

if [ ! -d "$source_dir/.git" ]; then
    mkdir -p "$source_dir"
    git -C "$source_dir" init --quiet
    git -C "$source_dir" fetch --quiet --depth 1 https://github.com/ghostlane-project/olcrtc "$revision"
    git -C "$source_dir" checkout --quiet --detach FETCH_HEAD
fi
test "$(git -C "$source_dir" rev-parse HEAD)" = "$revision"

for patch in "$root"/daemon/patches/olcrtc/*.patch; do
    if git -C "$source_dir" apply --reverse --check "$patch" 2>/dev/null; then
        continue
    fi
    git -C "$source_dir" apply --check "$patch"
    git -C "$source_dir" apply "$patch"
done
