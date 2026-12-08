#!/usr/bin/env bash
set -euo pipefail

: "${RUNNER_TEMP:?GitHub Actions runner temp directory is required}"

# Accept exactly one complete macOS signing credential set:
#   api:      MACOS_DEVELOPER_ID_P12_BASE64, MACOS_DEVELOPER_ID_P12_PASSWORD,
#             MACOS_NOTARY_KEY_BASE64, MACOS_NOTARY_KEY_ID, MACOS_NOTARY_ISSUER_ID
#   apple-id: APPLE_CERTIFICATE_BASE64, APPLE_CERTIFICATE_PASSWORD, APPLE_ID,
#             APPLE_APP_SPECIFIC_PASSWORD, APPLE_TEAM_ID
# Mixed or partial sets fail with a fixed message; secret values are never printed.
macos_api_secrets=(
    MACOS_DEVELOPER_ID_P12_BASE64
    MACOS_DEVELOPER_ID_P12_PASSWORD
    MACOS_NOTARY_KEY_BASE64
    MACOS_NOTARY_KEY_ID
    MACOS_NOTARY_ISSUER_ID
)
apple_id_secrets=(
    APPLE_CERTIFICATE_BASE64
    APPLE_CERTIFICATE_PASSWORD
    APPLE_ID
    APPLE_APP_SPECIFIC_PASSWORD
    APPLE_TEAM_ID
)

# Print how many of the named secret variables are set to a non-empty value.
# Only the fixed variable names above are evaluated; values are never echoed.
count_configured() {
    local name
    local n=0
    for name in "$@"; do
        if [[ -n "${!name:-}" ]]; then
            n=$((n + 1))
        fi
    done
    printf '%s' "$n"
}

# Print the team identifier a Developer ID Application display name ends with,
# e.g. "Developer ID Application: Example Ltd (ABCDEF1234)" -> ABCDEF1234.
identity_team() {
    local team=${1##*\(}
    team=${team%\)}
    [[ "$team" =~ ^[A-Z0-9]{10}$ ]] || return 1
    printf '%s\n' "$team"
}

case "$(count_configured "${macos_api_secrets[@]}"):$(count_configured "${apple_id_secrets[@]}")" in
    5:0) mode=api ;;
    0:5) mode=apple-id ;;
    0:0)
        echo 'No macOS signing secrets are configured. Configure exactly one complete set: the five MACOS_* App Store Connect API secrets, or the five APPLE_* Apple ID secrets.' >&2
        exit 1
        ;;
    *)
        echo 'The macOS signing secret sets are mixed or incomplete. Configure exactly one complete set: the five MACOS_* App Store Connect API secrets, or the five APPLE_* Apple ID secrets.' >&2
        exit 1
        ;;
esac
if [[ "$mode" == apple-id ]]; then
    if [[ ! "$APPLE_TEAM_ID" =~ ^[A-Z0-9]{10}$ ]]; then
        echo 'APPLE_TEAM_ID must be a 10-character Apple team identifier.' >&2
        exit 1
    fi
fi

umask 077
scratch=$(mktemp -d "$RUNNER_TEMP/keydock-signing.XXXXXX")
keychain="$scratch/release.keychain-db"
certificate="$scratch/developer-id.p12"
notary_key="$scratch/notary.p8"
original_search_list=()
search_list_changed=false
cleanup() {
    if [[ "$search_list_changed" == true ]]; then
        security list-keychains -d user -s ${original_search_list[@]+"${original_search_list[@]}"} >/dev/null ||
            echo 'Could not restore the original keychain search list.' >&2
    fi
    security delete-keychain "$keychain" >/dev/null 2>&1 || true
    rm -rf -- "$scratch"
}
trap cleanup EXIT
stage='decoding release credentials'
trap 'printf "macOS release failed while %s.\n" "$stage" >&2' ERR

if [[ "$mode" == api ]]; then
    printf '%s' "$MACOS_DEVELOPER_ID_P12_BASE64" | base64 -D > "$certificate"
    printf '%s' "$MACOS_NOTARY_KEY_BASE64" | base64 -D > "$notary_key"
    cert_password=$MACOS_DEVELOPER_ID_P12_PASSWORD
else
    printf '%s' "$APPLE_CERTIFICATE_BASE64" | base64 -D > "$certificate"
    cert_password=$APPLE_CERTIFICATE_PASSWORD
fi

stage='reading the keychain search list'
search_list=$(security list-keychains -d user)
while IFS= read -r entry; do
    if [[ "$entry" =~ ^[[:space:]]*\"(.*)\"[[:space:]]*$ ]]; then
        original_search_list+=("${BASH_REMATCH[1]}")
    fi
done <<< "$search_list"

stage='creating and unlocking the release keychain'
keychain_password=$(openssl rand -hex 24)
security create-keychain -p "$keychain_password" "$keychain"
security unlock-keychain -p "$keychain_password" "$keychain"
security set-keychain-settings -lut 5400 "$keychain"
stage='importing the Developer ID identity'
security import "$certificate" -f pkcs12 -k "$keychain" -P "$cert_password" -T /usr/bin/codesign -T /usr/bin/security
stage='authorizing codesign to use the private key'
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$keychain_password" "$keychain" >/dev/null
unset cert_password

stage='identifying the Developer ID certificate'
identities=$(security find-identity -v -p codesigning "$keychain")
identity=$(awk '/"Developer ID Application:/ { count++; identity = $2 } END { if (count == 1) print identity }' <<<"$identities")
if [[ ! "$identity" =~ ^[0-9A-F]{40}$ ]]; then
    echo 'The release keychain must contain exactly one valid Developer ID Application identity.' >&2
    exit 1
fi

# codesign also uses the search list to build the signing certificate chain.
stage='adding the release keychain to the search list'
security list-keychains -d user -s "$keychain" ${original_search_list[@]+"${original_search_list[@]}"}
search_list_changed=true

stage='storing and validating Apple notarization credentials'
profile=keydock-release
if [[ "$mode" == api ]]; then
    xcrun notarytool store-credentials "$profile" --keychain "$keychain" \
        --key "$notary_key" --key-id "$MACOS_NOTARY_KEY_ID" --issuer "$MACOS_NOTARY_ISSUER_ID" >/dev/null
else
    identity_name=$(awk '/"Developer ID Application:/ { count++; name = $0; sub(/^[^"]*"/, "", name); sub(/"$/, "", name) } END { if (count == 1) print name }' <<<"$identities")
    advertised_team=$(identity_team "$identity_name") || {
        echo 'The Developer ID Application identity does not advertise a team identifier.' >&2
        exit 1
    }
    if [[ "$advertised_team" != "$APPLE_TEAM_ID" ]]; then
        echo 'The Developer ID Application identity belongs to a different Apple team than APPLE_TEAM_ID.' >&2
        exit 1
    fi
    xcrun notarytool store-credentials "$profile" --keychain "$keychain" \
        --apple-id "$APPLE_ID" --password "$APPLE_APP_SPECIFIC_PASSWORD" --team-id "$APPLE_TEAM_ID" >/dev/null
fi
rm -f -- "$certificate" "$notary_key"
unset MACOS_DEVELOPER_ID_P12_BASE64 MACOS_DEVELOPER_ID_P12_PASSWORD
unset MACOS_NOTARY_KEY_BASE64 MACOS_NOTARY_KEY_ID MACOS_NOTARY_ISSUER_ID
unset APPLE_CERTIFICATE_BASE64 APPLE_CERTIFICATE_PASSWORD APPLE_ID
unset APPLE_APP_SPECIFIC_PASSWORD APPLE_TEAM_ID
unset keychain_password

stage='building, signing, and notarizing the disk image'
KEYDOCK_CODESIGN_IDENTITY="$identity" KEYDOCK_NOTARY_PROFILE="$profile" KEYDOCK_NOTARY_KEYCHAIN="$keychain" \
    bash packaging/build-macos.sh
