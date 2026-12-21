# Offline context supplied by the frozen offline build steps in docs/v2/runtime-candidate.md from the frozen build.
FROM scratch
COPY --chmod=0555 yreader /yreader
COPY --chmod=0555 migrator /migrator
COPY --chmod=0555 backup /backup
COPY --chmod=a=rX ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chmod=0555 dist/ /app/dist/
USER 10001:10001
ENV TZ=UTC YLREADER_V2_STATIC_DIR=/app/dist
ENTRYPOINT ["/yreader","--browser-v2"]
