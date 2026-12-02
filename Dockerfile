ARG RUNTIME_IMAGE=debian:bookworm-slim
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go schema.sql audit.sql operations.sql catalog_v4.sql integrations_v5.sql integrations_v6.sql integrations_v7.sql configuration_v8.sql workflows_v9.sql workspace_v10.sql emby_v11.sql emby_workflow_v12.sql metadata_v13.sql strm_v14.sql classification_v15.sql organized_v16.sql scrape_activity_v17.sql console_logs_v18.sql playback_cache_v19.sql library_presentation_v20.sql library_operations_v21.sql ./
COPY web/ ./web/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/panelio-media .

FROM ${RUNTIME_IMAGE}
USER root
RUN if ! command -v ffmpeg >/dev/null 2>&1 || [ ! -s /etc/ssl/certs/ca-certificates.crt ]; then \
        apt-get update && apt-get install -y --no-install-recommends ca-certificates ffmpeg; \
    fi \
    && if [ ! -f /usr/share/fonts/truetype/wqy/wqy-zenhei.ttc ]; then apt-get update && apt-get install -y --no-install-recommends fonts-wqy-zenhei; fi \
    && rm -rf /var/lib/apt/lists/* \
    && mkdir -p /transfer /cache && chown 65532:65532 /transfer /cache
ARG APP_VERSION=dev
ARG VCS_REF=unknown
LABEL org.opencontainers.image.title="Panelio Go" \
    org.opencontainers.image.source="https://github.com/qwer8856/Panelio-Go" \
    org.opencontainers.image.version="${APP_VERSION}" \
    org.opencontainers.image.revision="${VCS_REF}"
COPY --from=build /out/panelio-media /usr/local/bin/panelio-media
USER 65532:65532
ENV PANELIO_MEDIA_LISTEN=0.0.0.0:8097 PANELIO_MEDIA_PLAYBACK_LISTEN=0.0.0.0:6097
EXPOSE 8097 6097
HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=3 \
    CMD ["/usr/local/bin/panelio-media", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/panelio-media"]
CMD ["serve"]
