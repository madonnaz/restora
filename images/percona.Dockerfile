FROM percona/percona-xtrabackup:8.0@sha256:368c3429c4ccddc46eb88e7f6afb0dd31db28e5611a053f4bb6401e4251a3319 AS pxb
FROM percona/percona-server:8.0.36-28.1-multi@sha256:b1b7a982ebcaaea8abd669e9970f4072c12aeb43bf568d2156409bc7604bddef AS server

# Keep the server and backup tools compatible with the source database.
# Use a current runtime instead of inheriting the server's development image.
FROM oraclelinux:9-slim@sha256:4ac8fed5b0ea2aa5c23abf70b22eb49adadaa13cf3d557365e476b6403a48e37
RUN microdnf -y --setopt=install_weak_deps=0 update && \
    microdnf -y --setopt=install_weak_deps=0 install \
      libaio numactl-libs ncurses-libs procps-ng libstdc++ libgcrypt \
      systemd-libs readline lz4-libs libzstd openssl-libs && \
    microdnf clean all && \
    mkdir -p /var/lib/mysql /var/lib/mysql-files /usr/lib64/mysql/plugin && \
    ln -s /var/lib/mysql /work && \
    ln -s /usr/share/mysql /usr/share/percona-server && \
    chown 1001:1001 /var/lib/mysql /var/lib/mysql-files
COPY --from=server /usr/sbin/mysqld /usr/sbin/
COPY --from=server /usr/bin/mysql /usr/bin/
COPY --from=server /usr/share/percona-server/ /usr/share/mysql/
COPY --from=server /usr/lib64/mysql/private/ /usr/lib64/mysql/private/
COPY --from=server /usr/share/doc/percona-server-server/ /usr/share/doc/percona-server-server/
COPY --from=pxb /usr/bin/xtrabackup /usr/bin/xbstream /usr/bin/zstd /usr/bin/lz4 /usr/bin/
COPY --from=pxb /usr/lib/private/ /usr/lib/private/
COPY --from=pxb /usr/share/doc/percona-xtrabackup-80/LICENSE /usr/share/doc/percona-xtrabackup-80/LICENSE
ARG TARGETARCH
COPY ${TARGETARCH}/runner /usr/local/bin/restora-runner
ENV HOME=/tmp TMPDIR=/tmp
USER 1001:1001
RUN test -r /usr/share/mysql/english/errmsg.sys && mysqld --version && mysql --version && xtrabackup --version && xbstream --version && zstd --version && lz4 --version
ENTRYPOINT ["/usr/local/bin/restora-runner"]
