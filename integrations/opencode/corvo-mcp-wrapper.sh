#!/bin/sh
# OpenCode MCP launcher for Corvo. Loads CORVO_URL/CORVO_TOKEN from
# ~/.config/corvo/opencode.env (mode 0600) when not already present in the
# environment, then resolves CORVO_PROJECT_ID: explicit shell env first, then
# the nearest .corvo/project.json within the repository, then the env file
# fallback. Malformed or symlinked bindings fail closed. Finally execs the
# installed corvo-mcp binary.
ENV_FILE="${CORVO_OPENCODE_ENV:-$HOME/.config/corvo/opencode.env}"
MAX_BINDING_BYTES=65536
file_project=""

trim() {
  _trim="$1"
  _trim=${_trim%"${_trim##*[![:space:]]}"}
  _trim=${_trim#"${_trim%%[![:space:]]*}"}
  printf '%s' "$_trim"
}

read_binding_file() {
  _binding_file="$1"
  if [ -L "$_binding_file" ]; then
    printf 'corvo-mcp-wrapper: project binding %s must not be a symlink\n' "$_binding_file" >&2
    return 1
  fi
  if [ ! -f "$_binding_file" ]; then
    printf 'corvo-mcp-wrapper: project binding %s is not a regular file\n' "$_binding_file" >&2
    return 1
  fi
  _size=$(wc -c < "$_binding_file" 2>/dev/null | tr -d ' \t\r\n')
  case "$_size" in
    ""|*[!0-9]*)
      printf 'corvo-mcp-wrapper: cannot read project binding %s\n' "$_binding_file" >&2
      return 1
      ;;
  esac
  if [ "$_size" -gt "$MAX_BINDING_BYTES" ]; then
    printf 'corvo-mcp-wrapper: project binding %s exceeds %s bytes\n' "$_binding_file" "$MAX_BINDING_BYTES" >&2
    return 1
  fi
  _parsed=$(awk '
    function fail() { exit 1 }
    function skipws(   c) {
      while (p <= n) {
        c = substr(data, p, 1)
        if (c == " " || c == "\t" || c == "\r" || c == "\n") p++
        else break
      }
    }
    function hexval(h,   i, d, v) {
      v = 0
      for (i = 1; i <= 4; i++) {
        d = substr(h, i, 1)
        if (d ~ /[0-9]/) d = d + 0
        else if (d ~ /[a-f]/) d = index("abcdef", d) + 9
        else if (d ~ /[A-F]/) d = index("ABCDEF", d) + 9
        else fail()
        v = v * 16 + d
      }
      return v
    }
    function parse_string(   out, c, e, h, code) {
      if (substr(data, p, 1) != "\"") fail()
      p++
      out = ""
      while (p <= n) {
        c = substr(data, p, 1)
        p++
        if (c == "\"") return out
        if (c == "\\") {
          if (p > n) fail()
          e = substr(data, p, 1)
          p++
          if (e == "\"") out = out "\""
          else if (e == "\\") out = out "\\"
          else if (e == "/") out = out "/"
          else if (e == "b") out = out "\b"
          else if (e == "f") out = out "\f"
          else if (e == "n") out = out "\n"
          else if (e == "r") out = out "\r"
          else if (e == "t") out = out "\t"
          else if (e == "u") {
            if (p + 3 > n) fail()
            h = substr(data, p, 4)
            p += 4
            if (h !~ /^[0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f][0-9A-Fa-f]$/) fail()
            code = hexval(h)
            if (code < 32 || code > 126) fail()
            out = out sprintf("%c", code)
          } else fail()
        } else {
          if (c ~ /[[:cntrl:]]/) fail()
          out = out c
        }
      }
      fail()
    }
    {
      line = $0
      data = data line "\n"
    }
    END {
      n = length(data)
      p = 1
      project_found = 0
      workspace_found = 0
      project_val = ""
      skipws()
      if (substr(data, p, 1) != "{") fail()
      p++
      skipws()
      if (substr(data, p, 1) == "}") fail()
      while (1) {
        skipws()
        key = parse_string()
        if (key ~ /[[:cntrl:]]/) fail()
        skipws()
        if (substr(data, p, 1) != ":") fail()
        p++
        skipws()
        val = parse_string()
        if (val ~ /[[:cntrl:]]/) fail()
        if (key == "project_id") {
          if (project_found) fail()
          project_found = 1
          project_val = val
        } else if (key == "workspace_id") {
          if (workspace_found) fail()
          workspace_found = 1
        } else {
          fail()
        }
        skipws()
        c = substr(data, p, 1)
        if (c == ",") {
          p++
          continue
        }
        if (c == "}") {
          p++
          break
        }
        fail()
      }
      skipws()
      if (p <= n) fail()
      if (!project_found) fail()
      gsub(/^[ \t]+/, "", project_val)
      gsub(/[ \t]+$/, "", project_val)
      if (project_val == "") fail()
      print project_val
    }
  ' "$_binding_file" 2>/dev/null) || {
    printf 'corvo-mcp-wrapper: invalid project binding %s\n' "$_binding_file" >&2
    return 1
  }
  if [ -z "$_parsed" ]; then
    printf 'corvo-mcp-wrapper: invalid project binding %s\n' "$_binding_file" >&2
    return 1
  fi
  printf '%s\n' "$_parsed"
}

find_binding() {
  _start="$1"
  if [ ! -d "$_start" ]; then
    return 0
  fi
  _start=$(cd "$_start" 2>/dev/null && pwd -P) || return 0
  _boundary="$_start"
  _inside_repo=0
  _d="$_start"
  while :; do
    if [ -e "$_d/.git" ] || [ -L "$_d/.git" ]; then
      _boundary="$_d"
      _inside_repo=1
      break
    fi
    if [ "$_d" = "/" ]; then
      break
    fi
    _parent=${_d%/*}
    [ -n "$_parent" ] || _parent=/
    [ "$_parent" = "$_d" ] && break
    _d="$_parent"
  done
  _d="$_start"
  while :; do
    if [ "$_d" = "/" ]; then
      _corvo="/.corvo"
    else
      _corvo="$_d/.corvo"
    fi
    if [ -L "$_corvo" ]; then
      printf 'corvo-mcp-wrapper: %s must not be a symlink\n' "$_corvo" >&2
      return 1
    fi
    if [ -e "$_corvo" ]; then
      if [ ! -d "$_corvo" ]; then
        printf 'corvo-mcp-wrapper: %s is not a directory\n' "$_corvo" >&2
        return 1
      fi
      _binding="$_corvo/project.json"
      if [ -L "$_binding" ]; then
        printf 'corvo-mcp-wrapper: project binding %s must not be a symlink\n' "$_binding" >&2
        return 1
      fi
      if [ -e "$_binding" ]; then
        if ! read_binding_file "$_binding"; then
          return 1
        fi
        return 0
      fi
    fi
    if [ "$_d" = "$_boundary" ]; then
      break
    fi
    _parent=${_d%/*}
    [ -n "$_parent" ] || _parent=/
    [ "$_parent" = "$_d" ] && break
    _d="$_parent"
  done
  if [ "$_inside_repo" = "1" ]; then
    return 3
  fi
  return 0
}

if [ -L "$ENV_FILE" ]; then
  printf 'corvo-mcp-wrapper: env file %s must not be a symlink\n' "$ENV_FILE" >&2
  exit 1
fi
process_token=$(trim "${CORVO_TOKEN:-}")
file_token=""
file_agent_token=""
if [ -f "$ENV_FILE" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line=$(trim "$line")
    case "$line" in
      "" | "#"*) continue ;;
    esac
    case "$line" in
      *=*) ;;
      *) continue ;;
    esac
    key=$(trim "${line%%=*}")
    value=$(trim "${line#*=}")
    case "$key" in
      CORVO_URL)
        if [ -z "$(trim "$(printenv "$key" 2>/dev/null)")" ]; then
          export "$key=$value"
        fi
        ;;
      CORVO_TOKEN)
        file_token="$value"
        ;;
      CORVO_AGENT_TOKEN)
        file_agent_token="$value"
        ;;
      CORVO_PROJECT_ID)
        file_project="$value"
        ;;
    esac
  done < "$ENV_FILE"
fi
if [ -z "$process_token" ]; then
  if [ -n "$file_agent_token" ]; then
    export CORVO_TOKEN="$file_agent_token"
  elif [ -n "$file_token" ]; then
    export CORVO_TOKEN="$file_token"
  fi
fi

explicit_project=$(trim "${CORVO_PROJECT_ID:-}")
if [ -n "$explicit_project" ]; then
  export CORVO_PROJECT_ID="$explicit_project"
else
  resolved_project=""
  resolved_project=$(find_binding "$PWD")
  binding_status=$?
  if [ "$binding_status" -eq 1 ]; then
    exit 1
  fi
  if [ -n "$resolved_project" ]; then
    export CORVO_PROJECT_ID="$resolved_project"
  elif [ "$binding_status" -eq 0 ] && [ -n "$file_project" ]; then
    # Only use the global fallback outside any git repository; inside a repo
    # without .corvo/project.json fail closed to avoid crossing projects.
    export CORVO_PROJECT_ID="$file_project"
  fi
fi

exec "${CORVO_MCP_BIN:-$HOME/.local/bin/corvo-mcp}" "$@"
