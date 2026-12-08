#!/usr/bin/env bash
# Credential-handling regression for packaging/sign-macos-in-ci.sh.
#
# Every external signing tool (security, xcrun, codesign, bash, ...) is replaced
# by a logging stub, so the signing script is exercised without a real keychain,
# certificate or build. Runs on Linux and macOS, including the Ubuntu CI job.
set -euo pipefail

repo=$(cd -- "$(dirname -- "$0")/.." && pwd)
target="$repo/packaging/sign-macos-in-ci.sh"
[[ -f "$target" ]] || { echo "missing $target" >&2; exit 1; }
real_bash=$(command -v bash)

macos_vars=(MACOS_DEVELOPER_ID_P12_BASE64 MACOS_DEVELOPER_ID_P12_PASSWORD MACOS_NOTARY_KEY_BASE64 MACOS_NOTARY_KEY_ID MACOS_NOTARY_ISSUER_ID)
apple_vars=(APPLE_CERTIFICATE_BASE64 APPLE_CERTIFICATE_PASSWORD APPLE_ID APPLE_APP_SPECIFIC_PASSWORD APPLE_TEAM_ID)

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
stubs="$work/stubs"
mkdir -p "$stubs"

identity=0123456789ABCDEF0123456789ABCDEF01234567
for cmd in security xcrun codesign openssl base64 hdiutil plutil pkgbuild productbuild spctl osascript curl altool notarytool stapler bash; do
    cat > "$stubs/$cmd" <<STUB
#!/bin/sh
printf '%s\n' "$cmd \$*" >> "$work/tool.log" 2>/dev/null
if [ "\$1" = find-identity ]; then
    printf '  1) $identity "Developer ID Application: KeyDock (Y29QZHZ797)"\n'
fi
if [ "$cmd" = security ] && [ "\$1" = list-keychains ] && [ "\$#" = 3 ]; then
    printf '    "/fixture/login keychain.keychain-db"\n    "/fixture/System.keychain"\n'
fi
exit 0
STUB
    chmod +x "$stubs/$cmd"
done

run_script() { # name VAR=VALUE...
    local name=$1
    shift
    local -a env_args=()
    local var
    for var in "${macos_vars[@]}" "${apple_vars[@]}"; do
        env_args+=(-u "$var")
    done
    env_args+=("$@")
    local scratch="$work/tmp-$name"
    mkdir -p "$scratch"
    : > "$work/tool.log"
    PATH="$stubs:$PATH" RUNNER_TEMP="$scratch" \
        env "${env_args[@]}" "$real_bash" "$target" >"$work/out-$name.log" 2>&1
}

expect_fail() { # name [--late] VAR=VALUE...
    local name=$1
    shift
    local late=0
    if [[ "${1:-}" == --late ]]; then
        late=1
        shift
    fi
    if run_script "$name" "$@"; then
        echo "FAIL: case '$name' should be rejected but exited 0" >&2
        exit 1
    fi
    if [ "$late" -eq 0 ] && grep -q 'security create-keychain' "$work/tool.log"; then
        echo "FAIL: case '$name' was rejected only after keychain setup" >&2
        exit 1
    fi
    if [ "$late" -eq 1 ]; then
        echo "ok: '$name' rejected after the keychain stage"
    else
        echo "ok: '$name' rejected before signing setup"
    fi
}

expect_ok() {
    local name=$1
    shift
    if ! run_script "$name" "$@"; then
        echo "FAIL: case '$name' should pass but failed:" >&2
        cat "$work/out-$name.log" >&2
        exit 1
    fi
    if ! grep -q 'build-macos.sh' "$work/tool.log"; then
        echo "FAIL: case '$name' never handed off to packaging/build-macos.sh" >&2
        exit 1
    fi
    echo "ok: '$name' accepted and handed off to the build"
}

assert_log() { # description pattern, checked against the last case's tool log
    local description=$1
    local pattern=$2
    if ! grep -q -- "$pattern" "$work/tool.log"; then
        echo "FAIL: expected $description in the tool log" >&2
        exit 1
    fi
}

expect_fail missing-all
expect_fail macos-incomplete \
    MACOS_DEVELOPER_ID_P12_BASE64=dummy-p12 \
    MACOS_DEVELOPER_ID_P12_PASSWORD=dummy-p12-password
expect_fail apple-incomplete \
    APPLE_CERTIFICATE_BASE64=dummy-p12 \
    APPLE_CERTIFICATE_PASSWORD=dummy-p12-password \
    APPLE_ID=notary@example.com
expect_fail mixed-macos-plus-apple \
    MACOS_DEVELOPER_ID_P12_BASE64=dummy-p12 \
    MACOS_DEVELOPER_ID_P12_PASSWORD=dummy-p12-password \
    MACOS_NOTARY_KEY_BASE64=dummy-p8 \
    MACOS_NOTARY_KEY_ID=dummy-key-id \
    MACOS_NOTARY_ISSUER_ID=dummy-issuer \
    APPLE_APP_SPECIFIC_PASSWORD=dummy-app-password
expect_fail mixed-apple-plus-macos \
    APPLE_CERTIFICATE_BASE64=dummy-p12 \
    APPLE_CERTIFICATE_PASSWORD=dummy-p12-password \
    APPLE_ID=notary@example.com \
    APPLE_APP_SPECIFIC_PASSWORD=dummy-app-password \
    APPLE_TEAM_ID=Y29QZHZ797 \
    MACOS_NOTARY_KEY_ID=dummy-key-id
expect_ok macos-complete \
    MACOS_DEVELOPER_ID_P12_BASE64=dummy-p12 \
    MACOS_DEVELOPER_ID_P12_PASSWORD=dummy-p12-password \
    MACOS_NOTARY_KEY_BASE64=dummy-p8 \
    MACOS_NOTARY_KEY_ID=dummy-key-id \
    MACOS_NOTARY_ISSUER_ID=dummy-issuer
assert_log 'the macOS branch to pick the API key id' 'xcrun .*--key-id dummy-key-id'
expect_ok apple-complete \
    APPLE_CERTIFICATE_BASE64=dummy-p12 \
    APPLE_CERTIFICATE_PASSWORD=dummy-p12-password \
    APPLE_ID=notary@example.com \
    APPLE_APP_SPECIFIC_PASSWORD=dummy-app-password \
    APPLE_TEAM_ID=Y29QZHZ797
assert_log 'the Apple ID branch to pick --apple-id' 'xcrun .*--apple-id notary@example.com'
assert_log 'the Apple ID branch to pick the team id' 'xcrun .*--team-id Y29QZHZ797'
assert_log 'the release keychain before the original search list' 'security list-keychains -d user -s .*release.keychain-db /fixture/login keychain.keychain-db /fixture/System.keychain$'
assert_log 'the original search list restored' 'security list-keychains -d user -s /fixture/login keychain.keychain-db /fixture/System.keychain$'

expect_fail apple-team-mismatch --late \
    APPLE_CERTIFICATE_BASE64=dummy-p12 \
    APPLE_CERTIFICATE_PASSWORD=dummy-p12-password \
    APPLE_ID=notary@example.com \
    APPLE_APP_SPECIFIC_PASSWORD=dummy-app-password \
    APPLE_TEAM_ID=MISMATCH01

echo 'packaging/sign-macos-in-ci.sh credential regression passed'
