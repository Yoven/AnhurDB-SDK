#!/bin/sh
# mcp-headers_test.sh: offline tests for the MCP headersHelper (scripts/mcp-headers.sh).
#
# Run:  sh scripts/mcp-headers_test.sh
#
# Junior Tip [what this protects]: the helper exists so the Hermes MCP tools never borrow the
# key of the default Claude identity from the process environment. Every case below puts a
# DIFFERENT fake key in the process environment; if a future edit reads it, a case goes red.
# The suite uses a throwaway HOME with fake keys only; it never reads the real env file.

set -u

script_directory=$(cd "$(dirname "$0")" && pwd)
helper_script="$script_directory/mcp-headers.sh"
fake_home=$(mktemp -d)
trap 'rm -rf "$fake_home"' EXIT INT TERM
mkdir -p "$fake_home/.anhur-hermes-memory"
hermes_env_file="$fake_home/.anhur-hermes-memory/env"

tests_run=0
tests_failed=0

# assert_helper_prints runs the helper with the other identity's key in the process env and
# compares its stdout with the expected JSON.
assert_helper_prints() {
	case_name="$1"
	expected_output="$2"
	actual_output=$(HOME="$fake_home" ANHUR_API_KEY="other-identity-fake-key" sh "$helper_script")
	tests_run=$((tests_run + 1))
	if [ "$actual_output" = "$expected_output" ]; then
		printf '  ok   %s\n' "$case_name"
	else
		tests_failed=$((tests_failed + 1))
		printf '  FAIL %s\n     expected: %s\n     actual:   %s\n' "$case_name" "$expected_output" "$actual_output"
	fi
}

printf 'export ANHUR_API_KEY=hermes-fake-key.v1_A+b/c=\nexport ANHUR_URL=https://db.anhur.io\n' >"$hermes_env_file"
assert_helper_prints "Hermes file key wins over the process key" '{"X-API-Key":"hermes-fake-key.v1_A+b/c="}'

printf 'ANHUR_API_KEY=hermes-fake-no-export\n' >"$hermes_env_file"
assert_helper_prints "key without export is still read" '{"X-API-Key":"hermes-fake-no-export"}'

printf 'export ANHUR_URL=https://db.anhur.io\n' >"$hermes_env_file"
assert_helper_prints "file without a key sends no key (never the process key)" '{}'

rm -f "$hermes_env_file"
assert_helper_prints "missing file sends no key (never the process key)" '{}'

printf 'export ANHUR_API_KEY='"'"'bad"key'"'"'\n' >"$hermes_env_file"
assert_helper_prints "quote in the key is refused, JSON stays valid" '{}'

printf 'export ANHUR_API_KEY='"'"'two words'"'"'\n' >"$hermes_env_file"
assert_helper_prints "space in the key is refused" '{}'

printf '%s run, %s failed\n' "$tests_run" "$tests_failed"
[ "$tests_failed" -eq 0 ]
