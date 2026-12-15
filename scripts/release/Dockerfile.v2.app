FROM scratch
COPY --chmod=0555 yreader /yreader
COPY --chmod=0555 migrator /migrator
COPY --chmod=0555 backup /backup
# Preserve traversal on the parent trust/DNS directories; only the CA file is 0444.
COPY trust/ /etc/
COPY dist/ /app/dist/
USER 10001:10001
ENV TZ=UTC YLREADER_V2_STATIC_DIR=/app/dist
ENTRYPOINT ["/yreader","--browser-v2"]
