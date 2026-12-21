ARG PG=17
FROM postgres:${PG}-bookworm
# The runner starts as postgres and never switches users.
RUN rm -f /usr/local/bin/gosu
ARG TARGETARCH
COPY ${TARGETARCH}/runner /usr/local/bin/restora-runner
ENV HOME=/work TMPDIR=/work
USER postgres
ENTRYPOINT ["/usr/local/bin/restora-runner"]
