#!/usr/bin/env bash
# Verdict for a finished "altool --upload-app" run.

# Usage: altool_upload_failure_reason <exit_status> <output>
# Returns 0 when the upload succeeded; otherwise prints the reason and returns 1.
#
# altool logs "ERROR:" for part uploads it retries on its own, so those lines
# only count when the final success marker is missing. Matching uses bash
# patterns: "printf | grep -q" can fail with SIGPIPE under pipefail on large
# output and silently miss a match.
altool_upload_failure_reason() {
  local status="$1"
  local output="$2"

  if [[ "${status}" -ne 0 ]]; then
    echo "altool upload command failed with exit code ${status}"
    return 1
  fi

  if [[ "${output}" == *'"product-errors"'* ]]; then
    echo "altool reported product-errors during upload"
    return 1
  fi

  if [[ "${output}" == *'UPLOAD SUCCEEDED with no errors'* || "${output}" == *'"success-message"'* ]]; then
    return 0
  fi

  if [[ "${output}" == *'ERROR:'* ]]; then
    echo "altool reported upload errors"
    return 1
  fi
}
