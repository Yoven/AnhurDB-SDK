#!/bin/sh
# mcp-headers.sh: the headersHelper for this plugin's AnhurDB MCP server (.mcp.json).
#
# What it does: prints one JSON object, {"X-API-Key":"<the Hermes tenant key>"}, read from
# $HOME/.anhur-hermes-memory/env, the same file the memory hooks load. When there is no usable
# key it prints {} so the MCP endpoint answers 401 and the server shows as failed. The memory
# hooks do not depend on this script.
#
# Junior Tip [why a helper and not "${ANHUR_API_KEY}" in .mcp.json]: a static header is expanded
# from the Claude Code PROCESS environment. The default anhurdb-memory plugin tells users to put
# their (default-identity) key in exactly that variable, so a static header made the Hermes MCP
# tools authenticate as the OTHER tenant. The MCP gate binds the session to the connection key,
# so Hermes tool calls would then read and write the wrong memory, silently. Reading the Hermes
# env file here keeps the MCP tools on the same tenant as the Hermes hooks.
#
# Junior Tip [unset before sourcing]: the helper inherits Claude Code's environment. Without
# the unset, a Hermes env file that is missing or has no key would fall back to whatever key
# the process holds, which is the very cross-tenant leak this script exists to prevent.
#
# Junior Tip [no braces]: Claude Code expands ${NAME} inside the headersHelper string and in
# .mcp.json before any shell runs. Only plain $NAME is used here and in .mcp.json, so every
# expansion happens in this shell, from the Hermes file.
#
# The key is printed only to stdout, which Claude Code reads as the header value. It is never
# logged.

unset ANHUR_API_KEY
hermes_env_file="$HOME/.anhur-hermes-memory/env"
if [ -r "$hermes_env_file" ]; then
	# shellcheck disable=SC1090
	. "$hermes_env_file" >/dev/null 2>&1
fi

# Junior Tip [allow-list before JSON]: the value goes into a JSON string by printf. A quote or
# backslash in a malformed file would break the JSON (Claude Code then drops the helper) or
# inject another header, so only key-shaped characters pass; anything else is treated as no key.
case "$ANHUR_API_KEY" in
	"" | *[!A-Za-z0-9._~+/=:-]*)
		printf '{}\n'
		;;
	*)
		printf '{"X-API-Key":"%s"}\n' "$ANHUR_API_KEY"
		;;
esac
