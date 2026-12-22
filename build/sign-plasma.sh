#!/usr/bin/env bash
# Signs a release of Matty Plasma, the Linux desktop app, with Matty's two keys, RSA 4096 and
# ML-DSA-87: the same keys, key folder and algorithms as build/sign-release.sh, for the manifest
# the app's own tools/plasma_manifest.py writes.
# Usage: sign-plasma.sh [--unpinned] <key dir> <name.manifest.txt>
#
# Writes <name>.manifest.rsa.sig and <name>.manifest.mldsa87.sig beside the manifest, which the
# app's spec takes with --define 'matty_signed 1', and only once both have passed the checker the
# app check on the server uses, against the two certificates built into the plugin (with
# --unpinned, for a test with throwaway keys, against the keys' own alone). The manifest itself is
# only read. OpenSSL reads each key straight from its .p12 with -passin file:, so no password or
# key is ever on a command line, in the environment or in a file left behind.
# Needs: an openssl that signs ML-DSA-87 (3.5 or newer), stat, and Go (GO=... to name it).
set -euo pipefail

die() { printf '%s\n' "$*" >&2; exit 1; }

unpinned=no
if [[ "${1:-}" == --unpinned ]]; then unpinned=yes; shift; fi
[[ $# -eq 2 ]] || die "usage: sign-plasma.sh [--unpinned] <key dir> <name.manifest.txt>"
keys="$1"; manifest="$2"
repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO="${GO:-go}"

RSA_KS="$keys/matty-rsa.p12"
PQC_KS="$keys/matty-mldsa87.p12"
RSA_PASS="$keys/pass/matty-rsa.pass"
PQC_PASS="$keys/pass/matty-mldsa87.pass"
for f in "$RSA_KS" "$PQC_KS" "$RSA_PASS" "$PQC_PASS" "$manifest"; do
    [[ -f "$f" ]] || die "missing $f"
done
[[ "$manifest" == *.manifest.txt ]] || die "refusing: $manifest is not a .manifest.txt"
stem="${manifest%.manifest.txt}"
for f in "$stem.manifest.rsa.sig" "$stem.manifest.mldsa87.sig"; do
    if [[ -e "$f" || -L "$f" ]]; then die "refusing: $f already exists"; fi
done
command -v "$GO" >/dev/null || [[ -x "$GO" ]] || die "Go not found: set GO=/path/to/go"
openssl list -signature-algorithms 2>/dev/null | grep -q 'ML-DSA-87' || die "this openssl cannot sign ML-DSA-87"

umask 077
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

(cd "$repo" && "$GO" build -o "$tmp/checkrelease" ./build/checkrelease) || die "the checker did not build"

# What is signed is a copy, so that the bytes checked at the end are the bytes signed here.
cp -- "$manifest" "$tmp/plasma.manifest.txt"

# Refused before the keys are used: these signatures must never be over anything but a release of
# the desktop app.
{ read -r header && read -r product && read -r kind && read -r version; } <"$tmp/plasma.manifest.txt" || die "refusing: $manifest is not a manifest"
[[ "$header" == "matty-release-manifest 1" && "$product" == "product ceo.villa.matty" && "$kind" == "kind plasma" ]] \
    || die "refusing: $manifest is not a manifest of Matty Plasma"

openssl pkeyutl -sign -inkey "$RSA_KS" -passin "file:$RSA_PASS" \
    -digest sha512 -pkeyopt rsa_padding_mode:pss -pkeyopt rsa_pss_saltlen:64 -pkeyopt rsa_mgf1_md:sha512 \
    -in "$tmp/plasma.manifest.txt" -out "$tmp/plasma.manifest.rsa.sig" || die "RSA signing failed"
openssl pkeyutl -sign -inkey "$PQC_KS" -passin "file:$PQC_PASS" \
    -in "$tmp/plasma.manifest.txt" -out "$tmp/plasma.manifest.mldsa87.sig" || die "ML-DSA signing failed"

certificates=()
if [[ $unpinned == yes ]]; then
    openssl pkcs12 -in "$RSA_KS" -passin "file:$RSA_PASS" -nokeys -clcerts 2>/dev/null \
        | openssl x509 -outform DER -out "$tmp/rsa.der" || die "the RSA certificate does not read"
    openssl pkcs12 -in "$PQC_KS" -passin "file:$PQC_PASS" -nokeys -clcerts 2>/dev/null \
        | openssl x509 -outform DER -out "$tmp/mldsa87.der" || die "the ML-DSA certificate does not read"
    certificates=(-rsa-cert "$tmp/rsa.der" -mldsa-cert "$tmp/mldsa87.der")
fi
"$tmp/checkrelease" "${certificates[@]}" -version "${version#version }" -plasma "$tmp/plasma.manifest.txt" >"$tmp/check.txt" \
    || { cat "$tmp/check.txt" >&2; die "the signatures did not pass the checker; nothing was written"; }

for alg in rsa mldsa87; do
    install -m 644 -- "$tmp/plasma.manifest.$alg.sig" "$stem.manifest.$alg.sig"
done
cat "$tmp/check.txt"
if [[ $unpinned == yes ]]; then
    echo "Checked against these keys' own certificates only: no server takes this release unless they are Matty's."
fi
