#!/bin/sh
set -eu
prefix=$1
patcher=${PATCHELF:-patchelf}
command -v "$patcher" >/dev/null
case "$(go env GOARCH)" in
amd64) target=x86_64-unknown-linux-gnu ;;
arm64) target=aarch64-unknown-linux-gnu ;;
*) echo 'install: supported architectures are amd64 and arm64' >&2; exit 1 ;;
esac
module=$(go list -m -f '{{.Dir}}' github.com/k2-fsa/sherpa-onnx-go-linux/v2)
install -d "$prefix/bin" "$prefix/lib/skald" "$prefix/share/applications"
install -m 755 skald "$prefix/bin/skald"
"$patcher" --set-rpath '$ORIGIN/../lib/skald' "$prefix/bin/skald"
for name in libonnxruntime.so libsherpa-onnx-c-api.so libsherpa-onnx-cxx-api.so; do
    install -m 755 "$module/lib/$target/$name" "$prefix/lib/skald/$name"
    "$patcher" --set-rpath '$ORIGIN' "$prefix/lib/skald/$name"
done
install -m 644 skald.desktop "$prefix/share/applications/skald.desktop"
