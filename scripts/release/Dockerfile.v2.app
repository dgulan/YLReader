FROM scratch
COPY --chmod=0555 yreader /yreader
COPY --chmod=0555 migrator /migrator
COPY --chmod=0555 backup /backup
COPY --chmod=0444 ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY dist/ /app/dist/
USER 10001:10001
ENV TZ=UTC YLREADER_V2_STATIC_DIR=/app/dist
ENTRYPOINT ["/yreader","--browser-v2"]
