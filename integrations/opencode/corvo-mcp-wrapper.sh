#!/bin/sh
# OpenCode MCP launcher for Corvo. Loads CORVO_URL/CORVO_TOKEN/CORVO_PROJECT_ID
# from ~/.config/corvo/opencode.env (mode 0600) when not already present in the
# environment, then execs the installed corvo-mcp binary.
ENV_FILE="${CORVO_OPENCODE_ENV:-$HOME/.config/corvo/opencode.env}"
if [ -f "$ENV_FILE" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in
      "" | "#"*) continue ;;
    esac
    key=${line%%=*}
    value=${line#*=}
    case "$key" in
      CORVO_URL|CORVO_TOKEN|CORVO_PROJECT_ID)
        if [ -z "$(printenv "$key" 2>/dev/null)" ]; then
          export "$key=$value"
        fi
        ;;
    esac
  done < "$ENV_FILE"
fi
exec "${CORVO_MCP_BIN:-$HOME/.local/bin/corvo-mcp}" "$@"
