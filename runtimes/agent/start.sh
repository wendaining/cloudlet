#!/bin/sh
set -eu
if [ "$1" = codex ]
then
    umask 077
    mkdir -p "$CODEX_HOME"
    printf 'model = "%s"\n' "${CLOUDLET_MODEL:?}" > "$CODEX_HOME/config.toml"
    cat >> "$CODEX_HOME/config.toml" <<'EOF'
model_provider = "magpie"
[model_providers.magpie]
name = "Magpie"
base_url = "http://model:8080/v1"
wire_api = "responses"
EOF
fi
exec "$@"
