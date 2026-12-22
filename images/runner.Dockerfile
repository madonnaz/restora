FROM alpine:3.24
ARG PG=17
# Use packaged server and client tools so OS scans cover PostgreSQL itself.
# Both the Kubernetes Job and standalone sandbox use uid/gid 999.
RUN apk upgrade --no-cache && \
    apk add --no-cache ca-certificates icu-data-full tzdata \
      postgresql${PG} postgresql${PG}-client postgresql${PG}-contrib
# Alpine reserves 999 for the empty ping group. This image has no ping service.
RUN if grep -qx "ping:x:999:" /etc/group; then delgroup ping; fi && \
    sed -i 's/^postgres:x:70:70:/postgres:x:999:999:/' /etc/passwd && \
    sed -i 's/^postgres:x:70:/postgres:x:999:/' /etc/group && \
    test "$(id -u postgres):$(id -g postgres):$(id -gn postgres)" = 999:999:postgres
ARG TARGETARCH
COPY ${TARGETARCH}/runner /usr/local/bin/restora-runner
ENV HOME=/work TMPDIR=/work PATH=/usr/libexec/postgresql${PG}:${PATH}
USER 999:999
RUN for tool in postgres initdb pg_ctl pg_dump pg_restore psql; do \
      "$tool" --version | grep -F "PostgreSQL) ${PG}." || exit 1; \
    done
ENTRYPOINT ["/usr/local/bin/restora-runner"]
