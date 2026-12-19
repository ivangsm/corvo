#!/bin/sh
# OpenCode MCP launcher for Corvo. Loads CORVO_URL/CORVO_TOKEN from
# ~/.config/corvo/opencode.env (mode 0600) when not already present in the
# environment, then execs the installed corvo-mcp binary.
ENV_FILE="${CORVO_OPENCODE_ENV:-$HOME/.config/corvo/opencode.env}"
if [ -f "$ENV_FILE" ]; then
  while IFS='=' read -r key value; do
    case "$key" in
      CORVO_URL|CORVO_TOKEN)
        if [ -z "$(printenv "$key" 2>/dev/null)" ]; then
          export "$key=$value"
        fi
        ;;
    esac
  done < "$ENV_FILE"
fi
exec "${CORVO_MCP_BIN:-$HOME/.local/bin/corvo-mcp}" "$@"
