ARG PG=17
FROM postgres:${PG}-bookworm
COPY runner /usr/local/bin/restora-runner
ENV HOME=/work TMPDIR=/work
USER postgres
ENTRYPOINT ["/usr/local/bin/restora-runner"]
