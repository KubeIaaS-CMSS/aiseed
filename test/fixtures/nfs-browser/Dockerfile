ARG BASE_IMAGE=python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016
FROM ${BASE_IMAGE}
# Ganesha before 9.13 returns OP_ILLEGAL for directory delegations, causing
# EREMOTEIO on Linux 6.19+ clients (upstream issue 1385). Keep NFSv4.1 and use
# the fixed upstream release through Debian's signed backports repository.
RUN test "$(. /etc/os-release; printf '%s' "$VERSION_CODENAME")" = trixie \
 && printf '%s\n' 'deb https://deb.debian.org/debian trixie-backports main' > /etc/apt/sources.list.d/nfs-backports.list \
 && apt-get update \
 && apt-get install -y --no-install-recommends nfs-ganesha=9.14-1~bpo13+1 nfs-ganesha-vfs=9.14-1~bpo13+1 nfs-common python3 util-linux \
 && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /run/ganesha /var/lib/nfs/ganesha /export
