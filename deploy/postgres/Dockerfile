# Postgres 17 on Alpine, the image the production data directory was
# created with (musl: switching libc would change text collations and
# invalidate every text index), plus pgvector (migration 00028 creates the
# extension; the image keeps it).
# Pinned by digest to the postgres:17-alpine build the server runs
# (Postgres 17.11): CI tests this exact build, and a rebuild never picks
# another minor version or Alpine release by surprise. The base is built
# with LLVM, so JIT is on by default; the search transactions turn it off.
FROM postgres:17-alpine@sha256:18cfe3ef5e6815560c98237d6216d1e5119702fb0f3894c8785dd58b8bbe5d73

ARG PGVECTOR_VERSION=0.8.6
# The commit the tag named when it was pinned
# (git ls-remote https://github.com/pgvector/pgvector.git refs/tags/v0.8.6):
# a tag can be moved, a commit cannot, and this C code runs inside the
# database server. The build stops if the tag no longer names it. Change
# both together.
ARG PGVECTOR_COMMIT=8ee86c96f0fd72390f890aa8a336fda6d3ab4c6c

# Built from source for this exact server build. No JIT bitcode
# (with_llvm=no): the image's LLVM toolchain is not needed at runtime, and
# vector functions gain nothing from inlining. OPTFLAGS="" keeps the build
# portable instead of tuning it to the build machine's CPU.
RUN apk add --no-cache --virtual .pgvector-build build-base git \
 && git clone --depth 1 --branch "v${PGVECTOR_VERSION}" https://github.com/pgvector/pgvector.git /tmp/pgvector \
 && test "$(git -C /tmp/pgvector rev-parse HEAD)" = "${PGVECTOR_COMMIT}" \
 && make -C /tmp/pgvector with_llvm=no OPTFLAGS="" \
 && make -C /tmp/pgvector with_llvm=no install \
 && rm -rf /tmp/pgvector \
 && apk del .pgvector-build
