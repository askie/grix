#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# Overridable so the end-to-end case can be run against another script revision.
UPLOAD_SCRIPT="${UPLOAD_SCRIPT:-${ROOT_DIR}/frontend/scripts/ios_upload_appstore.sh}"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

fail_test() { echo "[ios-upload-result-test] FAIL: $*" >&2; exit 1; }

# Trimmed altool output; identifiers, URLs and local paths are removed.
retry_errors='2026-01-01 00:00:00.000 ERROR: [ContentDelivery.Uploader] WILL RETRY PART 4. Failed with error: Error Domain=NSURLErrorDomain Code=-1005 "The network connection was lost."
2026-01-01 00:00:00.000 ERROR: [ContentDelivery.Uploader] WILL RETRY PART 5. Failed with error: Error Domain=NSURLErrorDomain Code=-1005 "The network connection was lost."'
success_banner='UPLOAD SUCCEEDED with no errors'
success_json='{
  "success-message" : "No errors uploading archive."
}'
product_errors='{
  "product-errors" : [ { "message" : "Validation failed" } ]
}'

# End to end: the real upload script, with a fake xcrun that replays the output.
fake_ops="${tmp_dir}/grix-ops"
fake_bin="${tmp_dir}/bin"
mkdir -p "${fake_ops}/scripts" "${fake_bin}"
printf '#!/usr/bin/env bash\n' > "${fake_ops}/scripts/common_release_env.sh"
printf '#!/usr/bin/env bash\ncat "${FAKE_ALTOOL_OUTPUT}"\n' > "${fake_bin}/xcrun"
chmod +x "${fake_bin}/xcrun"
printf 'fixture\n' > "${tmp_dir}/Grix.ipa"
printf '%s\n' "${retry_errors}" "${success_banner}" "${success_json}" > "${tmp_dir}/altool.log"

GRIX_OPS_DIR="${fake_ops}" GRIX_RELEASE_UNIFIED_CALL=1 GRIX_RELEASE_ENTRYPOINT=frontend \
  APPSTORE_API_KEY_ID=test-key APPSTORE_API_ISSUER_ID=test-issuer \
  APPSTORE_API_PRIVATE_KEYS_DIR="${tmp_dir}" \
  FAKE_ALTOOL_OUTPUT="${tmp_dir}/altool.log" PATH="${fake_bin}:${PATH}" \
  bash "${UPLOAD_SCRIPT}" "${tmp_dir}/Grix.ipa" >/dev/null || \
  fail_test "upload that recovered after retries was reported as failed"

# shellcheck source=../../frontend/scripts/ios_altool_result.sh
. "${ROOT_DIR}/frontend/scripts/ios_altool_result.sh"

expect() {
  local name="$1" want="$2" status="$3" output="$4" got=0
  altool_upload_failure_reason "${status}" "${output}" >/dev/null || got=1
  [[ "${got}" -eq "${want}" ]] || fail_test "${name}: want rc=${want}, got rc=${got}"
}

# Larger than a pipe buffer, to catch matchers that break on early exit.
filler="$(head -c 300000 /dev/zero | tr '\0' 'x')"

expect "recovered, banner only" 0 0 "${retry_errors}
${success_banner}"
expect "recovered, json only" 0 0 "${retry_errors}
${success_json}"
expect "no marker and no error" 0 0 "Uploading..."
expect "nonzero exit despite success marker" 1 1 "${success_banner}"
expect "product-errors" 1 0 "${product_errors}"
expect "product-errors despite success marker" 1 0 "${success_banner}
${product_errors}"
expect "product-errors before large output" 1 0 "${product_errors}
${filler}"
expect "errors without success marker" 1 0 "${retry_errors}"

echo "[ios-upload-result-test] PASS"
