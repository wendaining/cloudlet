FROM node:24-bookworm-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202
COPY --chmod=0755 codex codex-code-mode-host /usr/local/bin/
COPY --chmod=0755 start.sh /usr/local/bin/cloudlet-start
WORKDIR /workspace
USER node
ENTRYPOINT ["/usr/local/bin/cloudlet-start"]
